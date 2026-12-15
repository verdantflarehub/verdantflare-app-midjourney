package management

import (
	"bytes"
	"context"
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
		Store:       db,
		Root:        root,
		MaxSlots:    4,
		MaxAccounts: 16,
		Proxy:       proxy.Policy{Default: "http://proxy.svc.cluster.local:1080", Hosts: []string{"proxy.svc.cluster.local"}, MinPort: 1080, MaxPort: 1099},
		Service:     svc,
		SlotState:   func(string) string { return "ready" },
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
	for _, token := range []string{"我的作品", "创建与编辑", "渠道管理", "4 宫格候选", "单张大图"} {
		if !strings.Contains(html, token) {
			t.Fatalf("index.html missing %q", token)
		}
	}
	for _, banned := range []string{"应用中心 /", "渠道管理 /", "A01", "T1.2", "prompt_vault"} {
		if strings.Contains(html, banned) {
			t.Fatalf("index.html contains banned copy %q", banned)
		}
	}
}
