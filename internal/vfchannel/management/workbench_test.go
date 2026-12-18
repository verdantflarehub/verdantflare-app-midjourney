package management

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ehmo/mj/internal/vfchannel/catalog"
	"github.com/ehmo/mj/internal/vfchannel/media"
	"github.com/ehmo/mj/internal/vfchannel/proxy"
	"github.com/ehmo/mj/internal/vfchannel/server"
	"github.com/ehmo/mj/internal/vfchannel/store"
)

func workbenchFixture(t *testing.T) (*API, http.Handler, string) {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "data")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(context.Background(), filepath.Join(dir, "channel.db"), "org")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.DB.Close() })
	if _, err = db.DB.Exec(`UPDATE accounts SET cached_json='{"mj_user_id":"mj_u1","plan_type":"Pro","can_relax":true,"can_private":true}' WHERE id='default'`); err != nil {
		t.Fatal(err)
	}
	cat := &catalog.Catalog{
		Schema:  1,
		Channel: "midjourney",
		Version: "0.1.25",
		Capabilities: []catalog.Capability{
			{ID: "mj.v9.generate", Type: "image", Model: "midjourney-v9", Operation: "image.generate", State: "adapter_connected_unverified"},
			{ID: "mj.v8_2.generate", Type: "image", Model: "midjourney-v8.2", Operation: "image.generate", State: "adapter_connected_unverified"},
			{ID: "mj.niji_8.generate", Type: "image", Model: "midjourney-niji-8", Operation: "image.generate", State: "adapter_connected_unverified"},
		},
	}
	svc := &server.Service{
		Store:     db,
		Root:      root,
		Ready:     func(string) bool { return true },
		Admission: cat.Gate,
		Catalog:   cat.Document,
	}
	a := &API{
		Store:                    db,
		Root:                     root,
		MaxSlots:                 4,
		MaxAccounts:              16,
		Proxy:                    proxy.Policy{Default: "http://proxy.svc.cluster.local:1080", Hosts: []string{"proxy.svc.cluster.local"}, MinPort: 1080, MaxPort: 1099},
		Service:                  svc,
		SlotState:                func(string) string { return "ready" },
		AllowLocalSubmitFallback: true,
	}
	h := a.Handler(server.Auth{Management: "manage", Runtime: "runtime", Internal: "internal", Organization: "org"})
	return a, h, root
}

func makePNGDataURL(t *testing.T, w, h int) ([]byte, string) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8((x * 17) & 255), G: uint8((y * 31) & 255), B: 140, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	return raw, "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)
}

func makeLargeNoisyPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewSource(42))
	rng.Read(img.Pix)
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if buf.Len() <= maxRawMediaBytes {
		t.Fatalf("expected noisy PNG > %d bytes, got %d", maxRawMediaBytes, buf.Len())
	}
	return buf.Bytes()
}

func makeMinimalVP8LWebP(w, h int) []byte {
	bits := uint32((w-1)&0x3fff) | (uint32((h-1)&0x3fff) << 14)
	payload := []byte{
		'W', 'E', 'B', 'P',
		'V', 'P', '8', 'L',
		10, 0, 0, 0,
		0x2f,
		byte(bits), byte(bits >> 8), byte(bits >> 16), byte(bits >> 24),
		0x10, 0x07, 0x10, 0x11, 0x11,
	}
	riffSize := uint32(len(payload))
	header := []byte{'R', 'I', 'F', 'F', byte(riffSize), byte(riffSize >> 8), byte(riffSize >> 16), byte(riffSize >> 24)}
	return append(header, payload...)
}

func expectTopLevelErrorCode(t *testing.T, status int, body []byte, wantStatus int, wantCode string) {
	t.Helper()
	if status != wantStatus {
		t.Fatalf("status=%d want=%d body=%s", status, wantStatus, string(body))
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("invalid error JSON: %v", err)
	}
	gotCode, _ := doc["code"].(string)
	if gotCode != wantCode {
		t.Fatalf("top-level code=%q want=%q body=%s", gotCode, wantCode, string(body))
	}
}

func TestStagedInputsAndWebPValidation(t *testing.T) {
	_, h, root := workbenchFixture(t)

	// Expired file in staged_inputs should be cleaned automatically on write.
	stagedDir := filepath.Join(root, "staged_inputs")
	if err := os.MkdirAll(stagedDir, 0700); err != nil {
		t.Fatal(err)
	}
	staleFile := filepath.Join(stagedDir, "in_0000000000000000")
	if err := os.WriteFile(staleFile, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-3 * time.Hour)
	if err := os.Chtimes(staleFile, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	_, pngURL := makePNGDataURL(t, 64, 48)
	body, _ := json.Marshal(map[string]any{"data_url": pngURL})
	w := invoke(h, "POST", "/v1/calls/inputs", string(body))
	if w.Code != 200 {
		t.Fatalf("stage png failed: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(staleFile); !os.IsNotExist(err) {
		t.Fatal("stale staged input was not cleaned")
	}

	var staged struct {
		Schema   int    `json:"schema_version"`
		InputID  string `json:"input_id"`
		MIMEType string `json:"mime_type"`
		Width    int    `json:"width"`
		Height   int    `json:"height"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &staged); err != nil {
		t.Fatal(err)
	}
	if staged.Schema != 1 || !strings.HasPrefix(staged.InputID, "in_") || staged.MIMEType != "image/png" || staged.Width != 64 || staged.Height != 48 {
		t.Fatalf("unexpected staged response: %+v", staged)
	}

	// Stage WebP header validation.
	webpBytes := makeMinimalVP8LWebP(320, 180)
	webpURL := "data:image/webp;base64," + base64.StdEncoding.EncodeToString(webpBytes)
	webpBody, _ := json.Marshal(map[string]any{"data_url": webpURL})
	wWebp := invoke(h, "POST", "/v1/calls/inputs", string(webpBody))
	if wWebp.Code != 200 {
		t.Fatalf("stage webp failed: %d %s", wWebp.Code, wWebp.Body.String())
	}
	if err := json.Unmarshal(wWebp.Body.Bytes(), &staged); err != nil || staged.MIMEType != "image/webp" || staged.Width != 320 || staged.Height != 180 {
		t.Fatalf("unexpected webp response: %+v err=%v", staged, err)
	}

	// Reject forged MIME / corrupt bytes with top-level UPPER_SNAKE_CASE code.
	bad := invoke(h, "POST", "/v1/calls/inputs", `{"data_url":"data:image/png;base64,bm90LWFuLWltYWdl"}`)
	expectTopLevelErrorCode(t, bad.Code, bad.Body.Bytes(), 422, "INVALID_FIELD")
}

func TestStudioSubmitSearchAndWorkReferenceEdit(t *testing.T) {
	a, h, root := workbenchFixture(t)

	// 1. Submit Midjourney v9 generation (even while catalog is adapter_connected_unverified).
	genPayload := `{
		"operation_id":"op_v9_gen_1",
		"model_id":"midjourney-v9",
		"mode":"generate",
		"prompt":"35mm 电影夜景青石码头与双层游艇暖色舱灯",
		"params":{
			"aspect_ratio":"16:9",
			"speed":"fast",
			"raw":true,
			"thinking":true,
			"stylize":220,
			"weird":50,
			"chaos":10,
			"sref":"104920",
			"sw":120,
			"no":"文字, 水印",
			"personalize":"pcode01"
		}
	}`
	w := invoke(h, "POST", "/v1/calls/submit", genPayload)
	if w.Code != 200 {
		t.Fatalf("v9 submit failed: %d %s", w.Code, w.Body.String())
	}
	var genRes struct {
		Schema int         `json:"schema_version"`
		Call   server.Call `json:"call"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &genRes); err != nil {
		t.Fatal(err)
	}
	if genRes.Call.ID == "" || genRes.Call.State != "queued" {
		t.Fatalf("unexpected submitted call: %+v", genRes.Call)
	}

	// Idempotent replay with same operation_id returns identical call_id.
	replay := invoke(h, "POST", "/v1/calls/submit", genPayload)
	if replay.Code != 200 || !strings.Contains(replay.Body.String(), genRes.Call.ID) {
		t.Fatalf("idempotent replay mismatch: %d %s", replay.Code, replay.Body.String())
	}

	// Guardrail: edit mode MUST reject midjourney-v9.
	_, pngURL := makePNGDataURL(t, 80, 60)
	v9EditBody, _ := json.Marshal(map[string]any{
		"operation_id": "op_v9_edit_bad",
		"model_id":     "midjourney-v9",
		"mode":         "edit",
		"prompt":       "编辑测试",
		"inputs":       []map[string]any{{"data_url": pngURL}},
	})
	v9Edit := invoke(h, "POST", "/v1/calls/submit", string(v9EditBody))
	expectTopLevelErrorCode(t, v9Edit.Code, v9Edit.Body.Bytes(), 422, "CAPABILITY_NOT_SUPPORTED")

	// Guardrail: thinking MUST reject midjourney-v8.2.
	v82Think := invoke(h, "POST", "/v1/calls/submit", `{"operation_id":"op_v82_think_bad","model_id":"midjourney-v8.2","mode":"generate","prompt":"测试","params":{"thinking":true}}`)
	expectTopLevelErrorCode(t, v82Think.Code, v82Think.Body.Bytes(), 422, "UNSUPPORTED_PARAMETER")

	// Simulate worker completing genRes.Call with 4 candidate PNG outputs.
	ctx := context.Background()
	if _, err := a.Service.Claim(ctx, genRes.Call.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := a.Service.SubmissionResult(ctx, genRes.Call.ID, "job_v9_1", 200, nil); err != nil {
		t.Fatal(err)
	}
	cellBytes, _ := makePNGDataURL(t, 960, 540)
	if err := media.Persist(root, genRes.Call.ID, "job_v9_1", [][]byte{cellBytes, cellBytes, cellBytes, cellBytes}, nil, func(m media.Manifest) error {
		return a.Service.CommitOutputs(ctx, m)
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Submit v8.2 Edit referencing candidate #2 of genRes.Call via source_call_id + output_idx, plus a staged input.
	stageReq, _ := json.Marshal(map[string]any{"data_url": pngURL})
	stageRes := invoke(h, "POST", "/v1/calls/inputs", string(stageReq))
	var staged struct {
		InputID string `json:"input_id"`
	}
	_ = json.Unmarshal(stageRes.Body.Bytes(), &staged)

	editReq, _ := json.Marshal(map[string]any{
		"operation_id": "op_v82_edit_1",
		"model_id":     "midjourney-v8.2",
		"mode":         "edit",
		"prompt":       "保持 @底图 船体结构不变，融合 @图片2 晨雾色彩",
		"params": map[string]any{
			"aspect_ratio": "16:9",
			"speed":        "fast",
			"raw":          true,
		},
		"inputs": []map[string]any{
			{"source_call_id": genRes.Call.ID, "output_idx": 2},
			{"input_id": staged.InputID},
		},
	})
	wEdit := invoke(h, "POST", "/v1/calls/submit", string(editReq))
	if wEdit.Code != 200 {
		t.Fatalf("v8.2 edit submit failed: %d %s", wEdit.Code, wEdit.Body.String())
	}
	var editOut struct {
		Call server.Call `json:"call"`
	}
	_ = json.Unmarshal(wEdit.Body.Bytes(), &editOut)

	// 3. Verify extended POST /v1/calls/search returns prompt, params, inputs (without disk path), and filters by model_id & state.
	searchRes := invoke(h, "POST", "/v1/calls/search", `{"model_id":"midjourney-v8.2","state":"queued","limit":20}`)
	if searchRes.Code != 200 {
		t.Fatalf("calls/search failed: %d %s", searchRes.Code, searchRes.Body.String())
	}
	if strings.Contains(searchRes.Body.String(), root) || strings.Contains(searchRes.Body.String(), "source_0") {
		t.Fatalf("disk path leaked in calls/search: %s", searchRes.Body.String())
	}
	var searchDoc struct {
		Items []struct {
			Call         server.Call      `json:"call"`
			AccountID    string           `json:"account_id"`
			AccountLabel string           `json:"account_label"`
			ModelID      string           `json:"model_id"`
			CapabilityID string           `json:"capability_id"`
			Speed        string           `json:"speed"`
			CreatedAt    string           `json:"created_at"`
			Prompt       string           `json:"prompt"`
			Params       map[string]any   `json:"params"`
			Inputs       []map[string]any `json:"inputs"`
		} `json:"items"`
		StateCounts map[string]int `json:"state_counts"`
	}
	if err := json.Unmarshal(searchRes.Body.Bytes(), &searchDoc); err != nil {
		t.Fatal(err)
	}
	if len(searchDoc.Items) != 1 {
		t.Fatalf("expected 1 filtered item, got %d", len(searchDoc.Items))
	}
	item := searchDoc.Items[0]
	if item.Call.ID != editOut.Call.ID || item.Prompt == "" || item.Params["mode"] != "edit" || item.Params["source"] != "studio-ui" || item.Params["aspect_ratio"] != "16:9" || len(item.Inputs) != 2 {
		t.Fatalf("unexpected search item enrichment: %+v", item)
	}
	if _, hasPath := item.Inputs[0]["path"]; hasPath {
		t.Fatal("input metadata must not expose path")
	}

	// Read back input #0 via POST /v1/calls/media kind:"input".
	inMedia := invoke(h, "POST", "/v1/calls/media", `{"call_id":"`+editOut.Call.ID+`","kind":"input","idx":0,"thumb":true}`)
	if inMedia.Code != 200 {
		t.Fatalf("input media read failed: %d %s", inMedia.Code, inMedia.Body.String())
	}
}

func TestCallsMediaThumbnailAndOversizedPNGUnder3_6MB(t *testing.T) {
	a, h, root := workbenchFixture(t)
	ctx := context.Background()

	// Submit and complete a call with a >2.65MB noisy PNG output (2048x1536).
	wSubmit := invoke(h, "POST", "/v1/calls/submit", `{"operation_id":"op_big_media","model_id":"midjourney-v9","mode":"generate","prompt":"高分辨率纹理压力测试","params":{"speed":"fast"}}`)
	if wSubmit.Code != 200 {
		t.Fatalf("submit failed: %d %s", wSubmit.Code, wSubmit.Body.String())
	}
	var submitted struct {
		Call server.Call `json:"call"`
	}
	_ = json.Unmarshal(wSubmit.Body.Bytes(), &submitted)
	callID := submitted.Call.ID

	if _, err := a.Service.Claim(ctx, callID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := a.Service.SubmissionResult(ctx, callID, "job_big_1", 200, nil); err != nil {
		t.Fatal(err)
	}
	bigPNG := makeLargeNoisyPNG(t, 1600, 1200)
	smallPNG, _ := makePNGDataURL(t, 1200, 800)
	if err := media.Persist(root, callID, "job_big_1", [][]byte{bigPNG, smallPNG, smallPNG, smallPNG}, nil, func(m media.Manifest) error {
		return a.Service.CommitOutputs(ctx, m)
	}); err != nil {
		t.Fatal(err)
	}

	// 1. thumb:true (and idx:0 fallback to idx:1) downsamples to max edge <= 480 JPEG.
	wThumb := invoke(h, "POST", "/v1/calls/media", `{"call_id":"`+callID+`","kind":"output","idx":0,"thumb":true}`)
	if wThumb.Code != 200 {
		t.Fatalf("thumb media failed: %d %s", wThumb.Code, wThumb.Body.String())
	}
	var thumbDoc struct {
		Idx      int    `json:"idx"`
		MIMEType string `json:"mime_type"`
		Width    int    `json:"width"`
		Height   int    `json:"height"`
		DataURL  string `json:"data_url"`
	}
	if err := json.Unmarshal(wThumb.Body.Bytes(), &thumbDoc); err != nil {
		t.Fatal(err)
	}
	if thumbDoc.Idx != 1 || thumbDoc.MIMEType != "image/jpeg" || thumbDoc.Width != 480 || thumbDoc.Height != 360 {
		t.Fatalf("unexpected thumb dimensions: %+v", thumbDoc)
	}

	// 2. thumb:false on >2.65MB PNG automatically re-encodes to high-quality JPEG strictly < 3,600,000 bytes!
	wFull := invoke(h, "POST", "/v1/calls/media", `{"call_id":"`+callID+`","kind":"output","idx":1,"thumb":false}`)
	if wFull.Code != 200 {
		t.Fatalf("full media failed: %d %s", wFull.Code, wFull.Body.String())
	}
	if wFull.Body.Len() >= 3_600_000 {
		t.Fatalf("JSON response exceeded 3.6MB guard: %d bytes", wFull.Body.Len())
	}
	var fullDoc struct {
		MIMEType string `json:"mime_type"`
		Width    int    `json:"width"`
		Height   int    `json:"height"`
		DataURL  string `json:"data_url"`
	}
	if err := json.Unmarshal(wFull.Body.Bytes(), &fullDoc); err != nil {
		t.Fatal(err)
	}
	if fullDoc.MIMEType != "image/jpeg" || !strings.HasPrefix(fullDoc.DataURL, "data:image/jpeg;base64,") {
		t.Fatalf("expected JPEG re-encoding, got %s", fullDoc.MIMEType)
	}
	rawJPG, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(fullDoc.DataURL, "data:image/jpeg;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = jpeg.Decode(bytes.NewReader(rawJPG)); err != nil {
		t.Fatalf("re-encoded JPEG invalid: %v", err)
	}

	// 3. Path traversal / missing call checks.
	wBadID := invoke(h, "POST", "/v1/calls/media", `{"call_id":"../etc/passwd","kind":"output","idx":1}`)
	expectTopLevelErrorCode(t, wBadID.Code, wBadID.Body.Bytes(), 422, "INVALID_FIELD")
	wMissing := invoke(h, "POST", "/v1/calls/media", `{"call_id":"call_deadbeef0000","kind":"output","idx":1}`)
	expectTopLevelErrorCode(t, wMissing.Code, wMissing.Body.Bytes(), 404, "CALL_NOT_FOUND")
}

func TestDashboardVersionMatchesRootAndThreePageWorkbenchAssets(t *testing.T) {
	_, declaration := dashboardDocuments()
	var doc struct {
		AppVersion string `json:"appVersion"`
	}
	if err := json.Unmarshal(declaration, &doc); err != nil {
		t.Fatal(err)
	}
	versionRaw, err := os.ReadFile(filepath.Join("..", "..", "..", "VERSION"))
	if err != nil {
		t.Fatal(err)
	}
	wantVersion := strings.TrimSpace(string(versionRaw))
	if doc.AppVersion != wantVersion {
		t.Fatalf("dashboard appVersion=%q want VERSION=%q", doc.AppVersion, wantVersion)
	}

	_, h, _ := workbenchFixture(t)
	html := invoke(h, "GET", "/index.html", "").Body.String()
	for _, token := range []string{
		"我的作品", "创建编辑", "风格库", "navStyles", "pageStyles", "渠道管理", "4 宫格候选", "单张大图",
		"worksCleanBtn",
		"singleStageWrap", "singlePrevBtn", "singleNextBtn", "singleStageDots",
		"lightboxPrevBtn", "lightboxNextBtn", "projectIdInput", "所属项目",
	} {
		if !strings.Contains(html, token) {
			t.Fatalf("index.html missing %q", token)
		}
	}
	js := invoke(h, "GET", "/dashboard.js", "").Body.String()
	for _, id := range []string{"styleOpen", "myProfiles", "saveProfile", "clearProfile"} {
		if strings.Contains(html, `id="`+id+`"`) {
			t.Fatalf("unexpected inline code shortcut %q", id)
		}
	}
	// Keep the approved creation rail in reading order, outside advanced settings.
	previous := -1
	for _, id := range []string{"modeCreateBtn", "parsePrompt", "promptInput", "refBox", "styleBox", "styleSlots", "srefInput", "profileBox", "pInput", "saveCombo", "chaosInput", "moreSettings", "styleUndo", "submitBtn", "stageCanvasBox", "reuseTools", "editCurrentCellBtn", "filmstrip"} {
		pos := strings.Index(html, `id="`+id+`"`)
		if pos <= previous {
			t.Fatalf("missing or misplaced v0.3 control %q", id)
		}
		previous = pos
	}
	if strings.Contains(js, "style=") {
		t.Fatal("dashboard.js must not contain inline style attributes under CSP")
	}
	if !strings.Contains(js, "Math.min(Math.max(480, (window.innerHeight || 1080) - 76), rawH)") {
		t.Fatal("dashboard.js must preserve the zero-outer-scrollbar syncHeight formula")
	}
	css := invoke(h, "GET", "/dashboard.css", "").Body.String()
	for _, token := range []string{"--quad-ar", "stage-single-wrap", "stage-nav-btn", "stage-single-dots"} {
		if !strings.Contains(css, token) {
			t.Fatalf("dashboard.css missing %q", token)
		}
	}
	if strings.Contains(html, "style=") {
		t.Fatal("index.html must not contain inline style attributes under CSP")
	}
	for _, banned := range []string{"应用中心 /", "渠道管理 /", "A01", "T1.2", "prompt_vault"} {
		if strings.Contains(html, banned) {
			t.Fatalf("index.html contains banned copy %q", banned)
		}
	}
}

func TestLegacySQLiteMigrationAndWorksCleanup(t *testing.T) {
	ctx := context.Background()

	// 1. Create a pre-v0.1.27 SQLite database whose calls table lacks gallery_hidden.
	legacyDir := t.TempDir()
	legacyDBPath := filepath.Join(legacyDir, "legacy_state.db")
	rawDB, err := sql.Open("sqlite", legacyDBPath)
	if err != nil {
		t.Fatal(err)
	}
	legacyDDL := `
CREATE TABLE accounts (
  id TEXT PRIMARY KEY, label TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1,
  priority INTEGER NOT NULL DEFAULT 100, proxy_url TEXT NOT NULL DEFAULT '',
  policy_json TEXT NOT NULL, pause_json TEXT NOT NULL DEFAULT '{}',
  throttle_json TEXT NOT NULL DEFAULT '{}', cached_json TEXT NOT NULL DEFAULT '{}',
  epoch INTEGER NOT NULL DEFAULT 0, revision INTEGER NOT NULL DEFAULT 1,
  archived_at TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE TABLE calls (
  call_id TEXT PRIMARY KEY, organization_id TEXT NOT NULL, idempotency_key TEXT NOT NULL,
  request_hash TEXT NOT NULL, domain_task_id TEXT NOT NULL, project_id TEXT NOT NULL,
  user_id TEXT NOT NULL, source TEXT NOT NULL DEFAULT 'image-mcp',
  account_id TEXT NOT NULL REFERENCES accounts(id), account_pinned INTEGER NOT NULL DEFAULT 0,
  requested_account TEXT, capability_id TEXT NOT NULL, model_id TEXT NOT NULL,
  speed TEXT NOT NULL, state TEXT NOT NULL, accepted INTEGER,
  reason_code TEXT NOT NULL DEFAULT '', provider_job_id TEXT NOT NULL DEFAULT '',
  parent_job_id TEXT NOT NULL DEFAULT '', budget_limit TEXT NOT NULL DEFAULT '',
  budget_estimate TEXT NOT NULL DEFAULT '', settlement_amount TEXT NOT NULL DEFAULT '',
  settlement_source TEXT NOT NULL DEFAULT 'estimate', params_json TEXT NOT NULL,
  validation_run INTEGER NOT NULL DEFAULT 0, resubmit_of TEXT REFERENCES calls(call_id),
  revision INTEGER NOT NULL DEFAULT 1, created_at TEXT NOT NULL,
  submitted_at TEXT, finished_at TEXT,
  UNIQUE (organization_id, idempotency_key)
);
INSERT INTO accounts(id,label,policy_json,created_at,updated_at) VALUES('default','默认账号',` + "'" + store.DefaultPolicy + "'" + `,'2026-04-01T00:00:00Z','2026-04-01T00:00:00Z');
INSERT INTO calls(call_id,organization_id,idempotency_key,request_hash,domain_task_id,project_id,user_id,account_id,capability_id,model_id,speed,state,params_json,created_at)
VALUES('call_legacy_01','org','k_legacy','h1','t1','p1','u1','default','mj.v9.generate','midjourney-v9','fast','failed','{}','2026-04-01T00:00:00Z');
`
	if _, err = rawDB.Exec(legacyDDL); err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	if err = rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded, err := store.Open(ctx, legacyDBPath, "org")
	if err != nil {
		t.Fatalf("store.Open failed on legacy DB without gallery_hidden: %v", err)
	}
	var legacyHidden int
	if err = upgraded.DB.QueryRow("SELECT gallery_hidden FROM calls WHERE call_id='call_legacy_01'").Scan(&legacyHidden); err != nil {
		upgraded.DB.Close()
		t.Fatalf("expected gallery_hidden column after store.Open migration: %v", err)
	}
	if legacyHidden != 0 {
		upgraded.DB.Close()
		t.Fatalf("expected default gallery_hidden=0, got %d", legacyHidden)
	}
	upgraded.DB.Close()

	// 2. Test POST /v1/calls/cleanup and POST /v1/calls/search exclude_hidden separation.
	a, h, root := workbenchFixture(t)

	// Invalid cleanup requests must return 422 with top-level "code":"INVALID_FIELD".
	badEmpty := invoke(h, "POST", "/v1/calls/cleanup", `{"items":[]}`)
	expectTopLevelErrorCode(t, badEmpty.Code, badEmpty.Body.Bytes(), 422, "INVALID_FIELD")
	badKind := invoke(h, "POST", "/v1/calls/cleanup", `{"items":[{"call_id":"call_1","kind":"unknown"}]}`)
	expectTopLevelErrorCode(t, badKind.Code, badKind.Body.Bytes(), 422, "INVALID_FIELD")
	badDup := invoke(h, "POST", "/v1/calls/cleanup", `{"items":[{"call_id":"call_1","kind":"failed"},{"call_id":"call_1","kind":"failed"}]}`)
	expectTopLevelErrorCode(t, badDup.Code, badDup.Body.Bytes(), 422, "INVALID_FIELD")

	// Prepare 4 calls:
	// (a) failedNoOutID: failed without outputs -> should be hidden (removed: 1)
	// (b) succeededOutID: succeeded with 4 persisted outputs -> must NEVER be hidden
	// (c) failedWithOutID: marked failed in DB despite having persisted call_outputs -> must NEVER be hidden (recovered: 1)
	// (d) unknownID: acceptance_unknown without outputs (with account submission_unknown pause) -> cleaned (removed: 1) and unblocks account pause
	// (e) activeRunningID: freshly running call without outputs -> must be safely retained (kept: 1)
	submitCall := func(opID string) string {
		t.Helper()
		payload := `{"operation_id":"` + opID + `","model_id":"midjourney-v9","mode":"generate","prompt":"清理任务契约测试 ` + opID + `","params":{"speed":"fast"}}`
		res := invoke(h, "POST", "/v1/calls/submit", payload)
		if res.Code != 200 {
			t.Fatalf("submit %s failed: %d %s", opID, res.Code, res.Body.String())
		}
		var doc struct {
			Call server.Call `json:"call"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return doc.Call.ID
	}

	failedNoOutID := submitCall("op_clean_failed_1")
	if _, err := a.Store.DB.Exec("UPDATE calls SET state='failed',reason_code='submit_rejected',finished_at=? WHERE call_id=?", store.Stamp(), failedNoOutID); err != nil {
		t.Fatal(err)
	}

	succeededOutID := submitCall("op_clean_ok_1")
	if _, err := a.Service.Claim(ctx, succeededOutID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := a.Service.SubmissionResult(ctx, succeededOutID, "job_clean_ok_1", 200, nil); err != nil {
		t.Fatal(err)
	}
	imgBytes, _ := makePNGDataURL(t, 320, 180)
	if err := media.Persist(root, succeededOutID, "job_clean_ok_1", [][]byte{imgBytes, imgBytes, imgBytes, imgBytes}, nil, func(m media.Manifest) error {
		return a.Service.CommitOutputs(ctx, m)
	}); err != nil {
		t.Fatal(err)
	}

	failedWithOutID := submitCall("op_clean_has_outputs_1")
	if _, err := a.Store.DB.Exec("UPDATE accounts SET throttle_json='{}' WHERE id='default'"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Service.Claim(ctx, failedWithOutID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := a.Service.SubmissionResult(ctx, failedWithOutID, "job_clean_has_out_1", 200, nil); err != nil {
		t.Fatal(err)
	}
	if err := media.Persist(root, failedWithOutID, "job_clean_has_out_1", [][]byte{imgBytes, imgBytes, imgBytes, imgBytes}, nil, func(m media.Manifest) error {
		return a.Service.CommitOutputs(ctx, m)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Store.DB.Exec("UPDATE calls SET state='failed',reason_code='late_error' WHERE call_id=?", failedWithOutID); err != nil {
		t.Fatal(err)
	}

	activeRunningID := submitCall("op_clean_running_1")
	if _, err := a.Store.DB.Exec("UPDATE calls SET state='running',provider_job_id='job_active_1' WHERE call_id=?", activeRunningID); err != nil {
		t.Fatal(err)
	}
	unknownID := submitCall("op_clean_unknown_1")
	if _, err := a.Store.DB.Exec("UPDATE calls SET state='acceptance_unknown',reason_code='submit_unknown' WHERE call_id=?", unknownID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Store.DB.Exec(`UPDATE accounts SET pause_json='{"blocks":{"submission_unknown":{"since":"2026-12-15T06:00:00Z","call_id":"`+unknownID+`"}}}' WHERE id='default'`); err != nil {
		t.Fatal(err)
	}

	// Verify cleanup_kind in POST /v1/calls/search before cleanup.
	preSearch := invoke(h, "POST", "/v1/calls/search", `{"exclude_hidden":true,"limit":20}`)
	if preSearch.Code != 200 {
		t.Fatalf("pre-cleanup search failed: %d %s", preSearch.Code, preSearch.Body.String())
	}
	var preDoc struct {
		Items []struct {
			Call          server.Call `json:"call"`
			GalleryHidden bool        `json:"gallery_hidden"`
			CleanupKind   string      `json:"cleanup_kind"`
		} `json:"items"`
		StateCounts map[string]int `json:"state_counts"`
	}
	if err := json.Unmarshal(preSearch.Body.Bytes(), &preDoc); err != nil {
		t.Fatal(err)
	}
	kindsByID := map[string]string{}
	for _, it := range preDoc.Items {
		kindsByID[it.Call.ID] = it.CleanupKind
	}
	if kindsByID[failedNoOutID] != "failed" {
		t.Fatalf("expected failedNoOutID cleanup_kind='failed', got %q", kindsByID[failedNoOutID])
	}
	if kindsByID[unknownID] != "review" {
		t.Fatalf("expected unknownID cleanup_kind='review', got %q", kindsByID[unknownID])
	}
	if kindsByID[succeededOutID] != "" {
		t.Fatalf("expected succeededOutID cleanup_kind='', got %q", kindsByID[succeededOutID])
	}

	// 3. Execute POST /v1/calls/cleanup on failedNoOutID -> removed: 1.
	cleanFailedRes := invoke(h, "POST", "/v1/calls/cleanup", `{"items":[{"call_id":"`+failedNoOutID+`","kind":"failed"}]}`)
	if cleanFailedRes.Code != 200 {
		t.Fatalf("cleanup failed call returned %d %s", cleanFailedRes.Code, cleanFailedRes.Body.String())
	}
	var cleanCounts struct {
		Schema    int `json:"schema_version"`
		Recovered int `json:"recovered"`
		Removed   int `json:"removed"`
		Kept      int `json:"kept"`
	}
	if err := json.Unmarshal(cleanFailedRes.Body.Bytes(), &cleanCounts); err != nil {
		t.Fatal(err)
	}
	if cleanCounts.Schema != 1 || cleanCounts.Removed != 1 || cleanCounts.Recovered != 0 || cleanCounts.Kept != 0 {
		t.Fatalf("unexpected cleanup response for failed call: %+v", cleanCounts)
	}

	// 4. Execute POST /v1/calls/cleanup on calls with outputs and freshly running call.
	cleanProtectedBody, _ := json.Marshal(map[string]any{
		"items": []map[string]string{
			{"call_id": succeededOutID, "kind": "failed"},
			{"call_id": failedWithOutID, "kind": "failed"},
			{"call_id": activeRunningID, "kind": "review"},
		},
	})
	cleanProtectedRes := invoke(h, "POST", "/v1/calls/cleanup", string(cleanProtectedBody))
	if cleanProtectedRes.Code != 200 {
		t.Fatalf("cleanup protected calls returned %d %s", cleanProtectedRes.Code, cleanProtectedRes.Body.String())
	}
	if err := json.Unmarshal(cleanProtectedRes.Body.Bytes(), &cleanCounts); err != nil {
		t.Fatal(err)
	}
	if cleanCounts.Removed != 0 || cleanCounts.Recovered != 1 || cleanCounts.Kept != 2 {
		t.Fatalf("expected {recovered:1, removed:0, kept:2}, got %+v", cleanCounts)
	}

	// Verify acceptance_unknown without outputs is closed, hidden from works, and clears submission_unknown pause.
	cleanUnknownRes := invoke(h, "POST", "/v1/calls/cleanup", `{"items":[{"call_id":"`+unknownID+`","kind":"review"}]}`)
	if cleanUnknownRes.Code != 200 {
		t.Fatalf("cleanup unknown call returned %d %s", cleanUnknownRes.Code, cleanUnknownRes.Body.String())
	}
	if err := json.Unmarshal(cleanUnknownRes.Body.Bytes(), &cleanCounts); err != nil {
		t.Fatal(err)
	}
	if cleanCounts.Removed != 1 || cleanCounts.Kept != 0 || cleanCounts.Recovered != 0 {
		t.Fatalf("expected acceptance_unknown cleanup to return removed:1, got %+v", cleanCounts)
	}
	var pauseJSON string
	if err := a.Store.DB.QueryRow("SELECT pause_json FROM accounts WHERE id='default'").Scan(&pauseJSON); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(pauseJSON, "submission_unknown") {
		t.Fatalf("expected submission_unknown pause to be cleared after cleaning last acceptance_unknown call, got %s", pauseJSON)
	}

	// 5. POST /v1/calls/search with {"exclude_hidden": true} omits failedNoOutID and cleaned unknownID,
	// while keeping succeededOutID, failedWithOutID (recovered to succeeded), and activeRunningID visible.
	worksSearch := invoke(h, "POST", "/v1/calls/search", `{"exclude_hidden":true,"limit":20}`)
	if worksSearch.Code != 200 {
		t.Fatalf("works search failed: %d %s", worksSearch.Code, worksSearch.Body.String())
	}
	var worksDoc struct {
		Items []struct {
			Call          server.Call `json:"call"`
			GalleryHidden bool        `json:"gallery_hidden"`
		} `json:"items"`
		StateCounts map[string]int `json:"state_counts"`
	}
	if err := json.Unmarshal(worksSearch.Body.Bytes(), &worksDoc); err != nil {
		t.Fatal(err)
	}
	if worksDoc.StateCounts["failed"] != 0 || worksDoc.StateCounts["acceptance_unknown"] != 0 {
		t.Fatalf("expected exclude_hidden state_counts[failed]==0 and [acceptance_unknown]==0, got %+v", worksDoc.StateCounts)
	}
	visibleSet := map[string]bool{}
	for _, it := range worksDoc.Items {
		if it.GalleryHidden {
			t.Fatalf("exclude_hidden returned hidden item %s", it.Call.ID)
		}
		visibleSet[it.Call.ID] = true
	}
	if visibleSet[failedNoOutID] || visibleSet[unknownID] {
		t.Fatalf("exclude_hidden should not return cleaned calls %s / %s", failedNoOutID, unknownID)
	}
	if !visibleSet[succeededOutID] || !visibleSet[failedWithOutID] || !visibleSet[activeRunningID] {
		t.Fatalf("protected calls must remain visible in works view: %+v", visibleSet)
	}

	// 6. POST /v1/calls/search without exclude_hidden (Page 3 management reconciliation ledger) still returns ALL 5 calls!
	adminSearch := invoke(h, "POST", "/v1/calls/search", `{"limit":20}`)
	if adminSearch.Code != 200 {
		t.Fatalf("admin search failed: %d %s", adminSearch.Code, adminSearch.Body.String())
	}
	var adminDoc struct {
		Items []struct {
			Call          server.Call `json:"call"`
			GalleryHidden bool        `json:"gallery_hidden"`
			CleanupKind   string      `json:"cleanup_kind"`
		} `json:"items"`
		StateCounts map[string]int `json:"state_counts"`
	}
	if err := json.Unmarshal(adminSearch.Body.Bytes(), &adminDoc); err != nil {
		t.Fatal(err)
	}
	if len(adminDoc.Items) != 5 || adminDoc.StateCounts["failed"] != 2 {
		t.Fatalf("expected all 5 calls and failed=2 in management ledger, got len=%d counts=%+v", len(adminDoc.Items), adminDoc.StateCounts)
	}
	foundHiddenInAdmin := false
	foundUnknownInAdmin := false
	for _, it := range adminDoc.Items {
		if it.Call.ID == failedNoOutID {
			foundHiddenInAdmin = true
			if !it.GalleryHidden || it.CleanupKind != "" {
				t.Fatalf("expected hidden call to report gallery_hidden=true and cleanup_kind='', got hidden=%v kind=%q", it.GalleryHidden, it.CleanupKind)
			}
		}
		if it.Call.ID == unknownID {
			foundUnknownInAdmin = true
			if !it.GalleryHidden || it.Call.State != "failed" || it.Call.Reason != "confirmed_not_accepted" {
				t.Fatalf("expected cleaned unknown call to be failed/confirmed_not_accepted and hidden, got hidden=%v state=%q reason=%q", it.GalleryHidden, it.Call.State, it.Call.Reason)
			}
		}
	}
	if !foundHiddenInAdmin || !foundUnknownInAdmin {
		t.Fatalf("management ledger missing cleaned calls: failed=%v unknown=%v", foundHiddenInAdmin, foundUnknownInAdmin)
	}
}
