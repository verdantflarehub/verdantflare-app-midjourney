package management

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ehmo/mj/internal/vfchannel/media"
)

func TestImageMCPNoProxyTransportIgnoresEnvAndChannelProxy(t *testing.T) {
	tr, ok := defaultNoProxyImageMCPClient.Transport.(*http.Transport)
	if !ok || tr == nil {
		t.Fatalf("expected *http.Transport on defaultNoProxyImageMCPClient, got %T", defaultNoProxyImageMCPClient.Transport)
	}
	if tr.Proxy != nil {
		t.Fatal("defaultNoProxyImageMCPClient Transport.Proxy must be nil so HTTP_PROXY / MIDJOURNEY_DEFAULT_PROXY are bypassed")
	}
	if defaultNoProxyImageMCPClient.Timeout != 60*time.Second {
		t.Fatalf("expected 60s timeout, got %v", defaultNoProxyImageMCPClient.Timeout)
	}
}

func TestImageMCPSSOTSearchMediaCleanupInputsAndSubmit(t *testing.T) {
	a, h, root := workbenchFixture(t)
	ctx := context.Background()

	// Rename default account label in local SQLite to verify local account enrichment on Image MCP tasks.
	if _, err := a.Store.DB.Exec(`UPDATE accounts SET label='主会员号 Pro-01' WHERE id='default'`); err != nil {
		t.Fatal(err)
	}

	// Seed a local SQLite call matching imgtask-mj-hist-1 via domain_task_id, plus a local-only call_... with persisted outputs.
	localSubmit := invoke(h, "POST", "/v1/calls/submit", `{"operation_id":"op_local_before_ssot","model_id":"midjourney-v9","mode":"generate","prompt":"本地渠道对账记录","params":{"speed":"fast"}}`)
	if localSubmit.Code != 200 {
		t.Fatalf("local submit failed: %d %s", localSubmit.Code, localSubmit.Body.String())
	}
	var localCreated struct {
		Call struct {
			ID string `json:"call_id"`
		} `json:"call"`
	}
	if err := json.Unmarshal(localSubmit.Body.Bytes(), &localCreated); err != nil {
		t.Fatal(err)
	}
	localCallID := localCreated.Call.ID
	if _, err := a.Service.Claim(ctx, localCallID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := a.Service.SubmissionResult(ctx, localCallID, "job_local_uuid_01", 200, nil); err != nil {
		t.Fatal(err)
	}
	localCellBytes, _ := makePNGDataURL(t, 320, 180)
	if err := media.Persist(root, localCallID, "job_local_uuid_01", [][]byte{localCellBytes, localCellBytes, localCellBytes, localCellBytes}, nil, func(m media.Manifest) error {
		return a.Service.CommitOutputs(ctx, m)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Store.DB.Exec(`UPDATE calls SET domain_task_id='imgtask-mj-hist-1' WHERE call_id=?`, localCallID); err != nil {
		t.Fatal(err)
	}

	// Prepare sample media bytes for mock Image MCP.
	thumbBytes := makeMinimalVP8LWebP(320, 180)
	thumbB64 := base64.StdEncoding.EncodeToString(thumbBytes)
	fullPNGBytes, pngDataURL := makePNGDataURL(t, 640, 360)
	half := len(fullPNGBytes) / 2
	chunk0B64 := base64.StdEncoding.EncodeToString(fullPNGBytes[:half])
	chunk1B64 := base64.StdEncoding.EncodeToString(fullPNGBytes[half:])
	bigNoisyPNG := makeLargeNoisyPNG(t, 1600, 1200)
	bigNoisyB64 := base64.StdEncoding.EncodeToString(bigNoisyPNG)

	var (
		mu              sync.Mutex
		queryCalls      int
		lastHeaders     http.Header
		lastCleanupBody map[string]any
		lastSubmitBody  map[string]any
		uploadedProj    string
		uploadedFile    string
		uploadedLen     int
	)

	const wantToken = "imgmcp-secret-token"
	fullHistoricalPrompt := "35mm 胶片电影级镜头，雨夜霓虹青石巷与古典旗袍人物回眸，冷暖光比立体塑形，零截断完整提示词"

	mockImageMCP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+wantToken {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"UNAUTHORIZED","error":"unauthorized"}`))
			return
		}
		mu.Lock()
		lastHeaders = r.Header.Clone()
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/tasks/query":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			queryCalls++
			mu.Unlock()

			if body["engine"] != "midjourney" {
				// Fallback project inference call (no engine filter)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tasks": []map[string]any{
						{"task_id": "imgtask-other-1", "project_id": "proj-studio-inferred", "engine": "codex", "status": "completed"},
					},
					"total":    1,
					"has_more": false,
				})
				return
			}

			_ = json.NewEncoder(w).Encode(map[string]any{
				"tasks": []map[string]any{
					{
						"task_id":         "imgtask-mj-hist-1",
						"project_id":      "proj-alpha-01",
						"idempotency_key": "idem-hist-1",
						"engine":          "midjourney",
						"model":           "midjourney-v9",
						"status":          "completed",
						"prompt_preview":  "35mm 胶片电影级镜头…",
						"created_at":      "2026-12-10T08:00:00Z",
						"artifact_id":     "art-cand-1",
						"received_count":  4,
						"outputWidth":     1456,
						"outputHeight":    816,
						"outputMediaType": "image/png",
						"request_params": map[string]any{
							"action":          "generate",
							"model":           "midjourney-v9",
							"prompt":          fullHistoricalPrompt,
							"aspect_ratio":    "16:9",
							"speed":           "turbo",
							"raw":             true,
							"thinking":        true,
							"stylize":         250,
							"negative_prompt": "水印, 模糊",
							"metadata": map[string]any{
								"candidates": []map[string]any{
									{"candidate_index": 0, "artifact_id": "art-cand-1", "sha256": "sha1", "width": 1456, "height": 816},
									{"candidate_index": 1, "artifact_id": "art-cand-2", "sha256": "sha2", "width": 1456, "height": 816},
									{"candidate_index": 2, "artifact_id": "art-cand-3", "sha256": "sha3", "width": 1456, "height": 816},
									{"candidate_index": 3, "artifact_id": "art-cand-4", "sha256": "sha4", "width": 1456, "height": 816},
								},
							},
						},
					},
					{
						"task_id":        "imgtask-mj-edit-2",
						"project_id":     "proj-alpha-01",
						"engine":         "midjourney",
						"model":          "midjourney-v8.2",
						"status":         "running",
						"created_at":     "2026-12-14T08:00:00Z",
						"received_count": 0,
						"request_params": map[string]any{
							"action":                 "edit",
							"model":                  "midjourney-v8.2",
							"prompt":                 "保持 @底图 构图不变，调整为黄昏暖光",
							"aspect_ratio":           "16:9",
							"source_artifact_id":     "art-cand-2",
							"reference_artifact_ids": []string{"art-ref-extra"},
						},
					},
					{
						"task_id":    "imgtask-mj-fail-3",
						"project_id": "proj-alpha-01",
						"engine":     "midjourney",
						"model":      "midjourney-niji-8",
						"status":     "failed",
						"error":      "provider_timeout",
						"created_at": "2026-12-14T09:00:00Z",
						"request_params": map[string]any{
							"action": "generate",
							"model":  "midjourney-niji-8",
							"prompt": "赛博朋克少女角色立绘",
						},
					},
				},
				"cleanup_candidates": []map[string]any{
					{"task_id": "imgtask-mj-edit-2", "project_id": "proj-alpha-01", "status": "running", "phase": "submission_unknown"},
					{"task_id": "imgtask-mj-fail-3", "project_id": "proj-alpha-01", "status": "failed", "phase": "failed"},
				},
				"total":    3,
				"has_more": false,
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/tasks/imgtask-mj-hist-1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"task_id":     "imgtask-mj-hist-1",
				"project_id":  "proj-alpha-01",
				"status":      "completed",
				"artifact_id": "art-cand-1",
				"outputs": []map[string]any{
					{"artifact_id": "art-cand-1", "media_type": "image/png", "width": 640, "height": 360},
					{"artifact_id": "art-cand-2", "media_type": "image/png", "width": 640, "height": 360},
					{"artifact_id": "art-cand-3", "media_type": "image/png", "width": 640, "height": 360},
					{"artifact_id": "art-cand-4", "media_type": "image/png", "width": 1600, "height": 1200},
				},
				"request_params": map[string]any{
					"source_artifact_id":     "art-input-src",
					"reference_artifact_ids": []string{"art-input-ref2"},
				},
			})

		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/thumbnail/320"):
			parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/artifacts/"), "/")
			aid := parts[0]
			_ = json.NewEncoder(w).Encode(map[string]any{
				"artifact_id": aid,
				"edge":        320,
				"media_type":  "image/webp",
				"data_b64":    thumbB64,
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/artifacts/art-cand-2/chunk/0":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"artifact_id":  "art-cand-2",
				"media_type":   "image/png",
				"chunk_index":  0,
				"total_chunks": 2,
				"data_b64":     chunk0B64,
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/artifacts/art-cand-2/chunk/1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"artifact_id":  "art-cand-2",
				"media_type":   "image/png",
				"chunk_index":  1,
				"total_chunks": 2,
				"data_b64":     chunk1B64,
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/artifacts/art-cand-4/chunk/0":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"artifact_id":  "art-cand-4",
				"media_type":   "image/png",
				"chunk_index":  0,
				"total_chunks": 1,
				"data_b64":     bigNoisyB64,
			})

		case r.Method == http.MethodPost && r.URL.Path == "/api/tasks/cleanup":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			lastCleanupBody = body
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":                    true,
				"recovered_count":       1,
				"cleaned_unknown_count": 0,
				"cleaned_failed_count":  1,
			})

		case r.Method == http.MethodPost && r.URL.Path == "/api/artifacts/upload":
			if err := r.ParseMultipartForm(4 << 20); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_multipart"}`))
				return
			}
			f, fh, err := r.FormFile("file")
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"file_is_required"}`))
				return
			}
			raw, _ := io.ReadAll(f)
			f.Close()
			mu.Lock()
			uploadedProj = r.FormValue("project_id")
			uploadedFile = fh.Filename
			uploadedLen = len(raw)
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":     "completed",
				"project_id": uploadedProj,
				"artifact": map[string]any{
					"artifact_id": "art-uploaded-99",
					"sha256":      "deadbeef99",
					"media_type":  "image/png",
					"metadata":    map[string]any{"width": 64, "height": 48},
				},
			})

		case r.Method == http.MethodPost && r.URL.Path == "/api/tasks":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			lastSubmitBody = body
			mu.Unlock()
			if body["prompt"] == "TRIGGER_UPSTREAM_REJECT" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"project_access_denied"}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"task_id":    "imgtask-mj-new-100",
				"project_id": body["project_id"],
				"engine":     "midjourney",
				"model":      body["model"],
				"status":     "queued",
				"created_at": "2026-12-15T06:30:00Z",
			})

		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"NOT_FOUND","error":"not_found"}`))
		}
	}))
	defer mockImageMCP.Close()

	a.ImageMCPURL = mockImageMCP.URL
	a.ImageMCPToken = wantToken
	a.ImageMCPClient = mockImageMCP.Client()

	doReq := func(method, path, body string) *httptest.ResponseRecorder {
		req := studioRequest(method, path, body)
		req.Header.Set("X-User-Id", "user-mengsk")
		req.Header.Set("X-Organization-Id", "org")
		req.Header.Set("X-Station-Id", "station-dev-01")
		req.Header.Set("X-VF-Include-NSFW", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	// 1. Page 3 (exclude_hidden: false) MUST keep reading local SQLite calls without touching Image MCP!
	wLedger := doReq("POST", "/v1/calls/search", `{"limit":50,"exclude_hidden":false}`)
	if wLedger.Code != 200 {
		t.Fatalf("ledger search failed: %d %s", wLedger.Code, wLedger.Body.String())
	}
	mu.Lock()
	gotQueriesBeforeSSOT := queryCalls
	mu.Unlock()
	if gotQueriesBeforeSSOT != 0 {
		t.Fatalf("exclude_hidden:false must not call Image MCP, got %d calls", gotQueriesBeforeSSOT)
	}
	if !strings.Contains(wLedger.Body.String(), localCallID) {
		t.Fatalf("expected local call %s in Page 3 ledger response: %s", localCallID, wLedger.Body.String())
	}

	// 2. Page 1 & Page 2 (exclude_hidden: true) MUST read Image MCP tasks, full prompts, 4-candidate outputs, and local account enrichment!
	wWorks := doReq("POST", "/v1/calls/search", `{"limit":100,"exclude_hidden":true}`)
	if wWorks.Code != 200 {
		t.Fatalf("SSOT works search failed: %d %s", wWorks.Code, wWorks.Body.String())
	}
	mu.Lock()
	hdrs := lastHeaders.Clone()
	mu.Unlock()
	if hdrs.Get("X-User-Id") != "user-mengsk" || hdrs.Get("X-Organization-Id") != "org" || hdrs.Get("X-Station-Id") != "station-dev-01" || hdrs.Get("X-VF-Include-NSFW") != "1" {
		t.Fatalf("Studio identity headers not forwarded to Image MCP: %+v", hdrs)
	}

	var worksDoc struct {
		DefaultProjectID string         `json:"default_project_id"`
		StateCounts      map[string]int `json:"state_counts"`
		Items            []struct {
			TaskID       string           `json:"task_id"`
			ProjectID    string           `json:"project_id"`
			AccountID    string           `json:"account_id"`
			AccountLabel string           `json:"account_label"`
			ModelID      string           `json:"model_id"`
			CapabilityID string           `json:"capability_id"`
			Speed        string           `json:"speed"`
			Prompt       string           `json:"prompt"`
			CleanupKind  string           `json:"cleanup_kind"`
			Params       map[string]any   `json:"params"`
			Inputs       []map[string]any `json:"inputs"`
			Call         struct {
				CallID        string           `json:"call_id"`
				State         string           `json:"state"`
				ProviderJobID string           `json:"provider_job_id"`
				Outputs       []map[string]any `json:"outputs"`
			} `json:"call"`
		} `json:"items"`
	}
	if err := json.Unmarshal(wWorks.Body.Bytes(), &worksDoc); err != nil {
		t.Fatal(err)
	}
	if worksDoc.DefaultProjectID != "proj-alpha-01" || len(worksDoc.Items) != 3 {
		t.Fatalf("unexpected SSOT search doc: default_project_id=%q items=%d", worksDoc.DefaultProjectID, len(worksDoc.Items))
	}
	first := worksDoc.Items[0]
	if first.Call.CallID != "imgtask-mj-hist-1" || first.Prompt != fullHistoricalPrompt {
		t.Fatalf("expected full prompt from Image MCP, got call_id=%q prompt=%q", first.Call.CallID, first.Prompt)
	}
	if first.AccountLabel != "主会员号 Pro-01" || first.Call.ProviderJobID != "job_local_uuid_01" || first.Speed != "fast" {
		t.Fatalf("local SQLite enrichment missing: %+v", first)
	}
	if first.CapabilityID != "mj.v9.generate" || len(first.Call.Outputs) != 4 || first.Call.Outputs[1]["artifact_id"] != "art-cand-2" {
		t.Fatalf("expected 4 candidate outputs with artifact_ids, got %+v", first.Call.Outputs)
	}
	if first.Params["no"] != "水印, 模糊" || first.Params["raw"] != true || first.Params["thinking"] != true {
		t.Fatalf("unexpected mapped params: %+v", first.Params)
	}
	second := worksDoc.Items[1]
	if second.Call.State != "acceptance_unknown" || second.CleanupKind != "review" || second.CapabilityID != "mj.v8_2.edit" || len(second.Inputs) != 2 {
		t.Fatalf("expected running cleanup candidate mapped to acceptance_unknown/review with 2 inputs, got %+v", second)
	}
	if second.Inputs[0]["artifact_id"] != "art-cand-2" || second.Inputs[1]["artifact_id"] != "art-ref-extra" {
		t.Fatalf("unexpected edit inputs mapping: %+v", second.Inputs)
	}
	third := worksDoc.Items[2]
	if third.Call.State != "failed" || third.CleanupKind != "failed" || third.CapabilityID != "mj.niji_8.generate" {
		t.Fatalf("unexpected failed item mapping: %+v", third)
	}
	if worksDoc.StateCounts["succeeded"] != 1 || worksDoc.StateCounts["acceptance_unknown"] != 1 || worksDoc.StateCounts["failed"] != 1 {
		t.Fatalf("unexpected state_counts: %+v", worksDoc.StateCounts)
	}

	// 3. POST /v1/calls/media:
	// (a) Direct artifact_id thumbnail
	wThumb := doReq("POST", "/v1/calls/media", `{"call_id":"imgtask-mj-hist-1","artifact_id":"art-cand-2","kind":"output","idx":2,"thumb":true}`)
	if wThumb.Code != 200 {
		t.Fatalf("SSOT thumb failed: %d %s", wThumb.Code, wThumb.Body.String())
	}
	var mediaRes map[string]any
	_ = json.Unmarshal(wThumb.Body.Bytes(), &mediaRes)
	if mediaRes["artifact_id"] != "art-cand-2" || mediaRes["mime"] != "image/webp" || !strings.HasPrefix(mediaRes["data_url"].(string), "data:image/webp;base64,") {
		t.Fatalf("unexpected SSOT thumb response: %+v", mediaRes)
	}

	// (b) Multi-chunk full output resolved via call_id + index (without passing artifact_id)
	wFull := doReq("POST", "/v1/calls/media", `{"call_id":"imgtask-mj-hist-1","kind":"output","index":2,"thumb":false}`)
	if wFull.Code != 200 {
		t.Fatalf("SSOT multi-chunk media failed: %d %s", wFull.Code, wFull.Body.String())
	}
	_ = json.Unmarshal(wFull.Body.Bytes(), &mediaRes)
	if mediaRes["artifact_id"] != "art-cand-2" || mediaRes["data_url"] != pngDataURL {
		t.Fatalf("reassembled 2-chunk PNG mismatch: got artifact_id=%v", mediaRes["artifact_id"])
	}

	// (c) Oversized >2.8MiB full output downscaled safely under Studio 4MiB JSON cap
	wOversized := doReq("POST", "/v1/calls/media", `{"call_id":"imgtask-mj-hist-1","artifact_id":"art-cand-4","kind":"output","index":4,"thumb":false}`)
	if wOversized.Code != 200 || wOversized.Body.Len() >= maxJSONMediaBytes {
		t.Fatalf("SSOT oversized media failed or exceeded cap: status=%d len=%d", wOversized.Code, wOversized.Body.Len())
	}

	// (d) Legacy local call_... fallback still reads from local disk
	wLegacyLocal := doReq("POST", "/v1/calls/media", `{"call_id":"`+localCallID+`","kind":"output","idx":1,"thumb":true}`)
	if wLegacyLocal.Code != 200 {
		t.Fatalf("legacy local call media fallback failed: %d %s", wLegacyLocal.Code, wLegacyLocal.Body.String())
	}

	// 4. POST /v1/calls/cleanup proxies to Image MCP POST /api/tasks/cleanup
	wClean := doReq("POST", "/v1/calls/cleanup", `{"items":[{"call_id":"imgtask-mj-edit-2","kind":"review"},{"call_id":"imgtask-mj-fail-3","kind":"failed"}]}`)
	if wClean.Code != 200 {
		t.Fatalf("SSOT cleanup failed: %d %s", wClean.Code, wClean.Body.String())
	}
	var cleanRes map[string]any
	_ = json.Unmarshal(wClean.Body.Bytes(), &cleanRes)
	if cleanRes["recovered"] != float64(1) || cleanRes["removed"] != float64(1) || cleanRes["kept"] != float64(0) {
		t.Fatalf("unexpected cleanup result: %+v", cleanRes)
	}
	mu.Lock()
	gotCleanReq := lastCleanupBody
	mu.Unlock()
	if gotCleanReq["engine"] != "midjourney" || gotCleanReq["clean_unknown"] != true || gotCleanReq["clean_failed"] != true {
		t.Fatalf("unexpected upstream cleanup payload: %+v", gotCleanReq)
	}

	// 5. POST /v1/calls/inputs infers project_id when omitted and uploads multipart/form-data to Image MCP
	rawSmall, smallDataURL := makePNGDataURL(t, 64, 48)
	inReqBody, _ := json.Marshal(map[string]any{"data_url": smallDataURL, "filename": "ref_01.png"})
	wInput := doReq("POST", "/v1/calls/inputs", string(inReqBody))
	if wInput.Code != 200 {
		t.Fatalf("SSOT inputs upload failed: %d %s", wInput.Code, wInput.Body.String())
	}
	var inRes map[string]any
	_ = json.Unmarshal(wInput.Body.Bytes(), &inRes)
	if inRes["artifact_id"] != "art-uploaded-99" || inRes["input_id"] != "art-uploaded-99" || inRes["project_id"] != "proj-studio-inferred" {
		t.Fatalf("unexpected SSOT input upload response: %+v", inRes)
	}
	mu.Lock()
	if uploadedProj != "proj-studio-inferred" || uploadedFile != "ref_01.png" || uploadedLen != len(rawSmall) {
		mu.Unlock()
		t.Fatalf("multipart upload mismatch: proj=%q file=%q len=%d wantLen=%d", uploadedProj, uploadedFile, uploadedLen, len(rawSmall))
	}
	mu.Unlock()

	// 6. POST /v1/calls/submit in edit mode reuses candidate artifact_id + uploaded artifact_id directly on Image MCP POST /api/tasks
	submitEditPayload := `{
		"operation_id":"op_ssot_edit_01",
		"project_id":"proj-alpha-01",
		"account_id":"default",
		"model_id":"midjourney-v8.2",
		"mode":"edit",
		"prompt":"保持 @底图 人物神态，融合 @图片2 霓虹雨景",
		"params":{
			"aspect_ratio":"16:9",
			"speed":"fast",
			"raw":true,
			"stylize":180,
			"sref":"2048",
			"sw":150,
			"no":"文字, 边框",
			"personalize":"p99"
		},
		"inputs":[
			{"artifact_id":"art-cand-2"},
			{"input_id":"art-uploaded-99"}
		]
	}`
	wSub := doReq("POST", "/v1/calls/submit", submitEditPayload)
	if wSub.Code != 200 {
		t.Fatalf("SSOT edit submit failed: %d %s", wSub.Code, wSub.Body.String())
	}
	var subRes struct {
		TaskID    string `json:"task_id"`
		ProjectID string `json:"project_id"`
		Call      struct {
			CallID string `json:"call_id"`
			State  string `json:"state"`
		} `json:"call"`
	}
	if err := json.Unmarshal(wSub.Body.Bytes(), &subRes); err != nil {
		t.Fatal(err)
	}
	if subRes.TaskID != "imgtask-mj-new-100" || subRes.Call.CallID != "imgtask-mj-new-100" || subRes.Call.State != "queued" {
		t.Fatalf("unexpected SSOT submit response: %+v", subRes)
	}
	mu.Lock()
	gotSub := lastSubmitBody
	mu.Unlock()
	if gotSub["engine"] != "midjourney" || gotSub["project_id"] != "proj-alpha-01" || gotSub["action"] != "edit" || gotSub["source_artifact_id"] != "art-cand-2" || gotSub["negative_prompt"] != "文字, 边框" || gotSub["channel_account_id"] != "default" {
		t.Fatalf("unexpected upstream POST /api/tasks payload: %+v", gotSub)
	}
	refs, _ := gotSub["reference_artifact_ids"].([]any)
	if len(refs) != 1 || refs[0] != "art-uploaded-99" {
		t.Fatalf("expected reference_artifact_ids=[art-uploaded-99], got %+v", gotSub["reference_artifact_ids"])
	}

	weighted := doReq("POST", "/v1/calls/submit", `{"operation_id":"op_ssot_style","project_id":"proj-alpha-01","model_id":"midjourney-v9","mode":"generate","prompt":"cloud","params":{"thinking":true,"sw":100,"style_references":[{"artifact_id":"art-1111111111111111","weight":30},{"artifact_id":"art-2222222222222222","weight":50}]}}`)
	mu.Lock()
	styled := lastSubmitBody
	mu.Unlock()
	styles, _ := styled["style_references"].([]any)
	if weighted.Code != 200 || len(styles) != 2 || styled["action"] != "generate" || styled["thinking"] != true || styled["reference_artifact_ids"] != nil {
		t.Fatalf("weighted generation failed %d %+v", weighted.Code, styled)
	}

	portrait := doReq("POST", "/v1/calls/submit", `{"operation_id":"op_ssot_iw","project_id":"proj-alpha-01","model_id":"midjourney-v9","mode":"generate","prompt":"portrait","params":{"iw":3},"inputs":[{"artifact_id":"art-cand-2"}]}`)
	mu.Lock()
	gotPortrait := lastSubmitBody
	mu.Unlock()
	refs, _ = gotPortrait["reference_artifact_ids"].([]any)
	if portrait.Code != 200 || gotPortrait["iw"] != float64(3) || len(refs) != 1 || refs[0] != "art-cand-2" {
		t.Fatalf("image weight missing: %d %+v", portrait.Code, gotPortrait)
	}

	// Upstream >=400 errors MUST carry top-level UPPER_SNAKE_CASE "code".
	wRej := doReq("POST", "/v1/calls/submit", `{"operation_id":"op_ssot_rej","project_id":"proj-alpha-01","model_id":"midjourney-v9","mode":"generate","prompt":"TRIGGER_UPSTREAM_REJECT"}`)
	expectTopLevelErrorCode(t, wRej.Code, wRej.Body.Bytes(), 422, "PROJECT_ACCESS_DENIED")

	_ = bytes.MinRead
}

func TestSubmitFailClosedWithoutImageMCP(t *testing.T) {
	a, h, _ := workbenchFixture(t)
	a.AllowLocalSubmitFallback = false
	a.ImageMCPURL = ""

	wAcc := invoke(h, "POST", "/v1/accounts/search", `{}`)
	if wAcc.Code != 200 {
		t.Fatalf("accounts/search failed: %d %s", wAcc.Code, wAcc.Body.String())
	}
	var accDoc struct {
		ImageMCPSSOT bool `json:"image_mcp_ssot"`
	}
	if err := json.Unmarshal(wAcc.Body.Bytes(), &accDoc); err != nil {
		t.Fatal(err)
	}
	if accDoc.ImageMCPSSOT {
		t.Fatalf("expected image_mcp_ssot=false when ImageMCPURL is empty")
	}

	wSub := invoke(h, "POST", "/v1/calls/submit", `{"operation_id":"op_fail_closed","model_id":"midjourney-v9","mode":"generate","prompt":"must not bypass image mcp","params":{"speed":"fast"}}`)
	expectTopLevelErrorCode(t, wSub.Code, wSub.Body.Bytes(), 503, "IMAGE_MCP_REQUIRED")

	var cnt int
	if err := a.Store.DB.QueryRow(`SELECT count(*) FROM calls`).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 0 {
		t.Fatalf("expected 0 local calls when fail-closed, got %d", cnt)
	}
}
