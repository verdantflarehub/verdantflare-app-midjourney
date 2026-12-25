package management

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ehmo/mj/internal/vfchannel/media"
	"github.com/ehmo/mj/internal/vfchannel/server"
)

const DefaultImageMCPURL = "http://image-mcp-server.verdantflare-app.svc.cluster.local:8000"

var (
	defaultNoProxyImageMCPClient = &http.Client{
		Timeout:   60 * time.Second,
		Transport: &http.Transport{Proxy: nil},
	}
	safeImageMCPIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	nonCodeCharPattern    = regexp.MustCompile(`[^A-Z0-9_]+`)
)

var forwardedStudioHeaders = []string{
	"X-User-Id",
	"X-Organization-Id",
	"X-Station-Id",
	"X-VF-Include-NSFW",
}

func (a *API) imageMCPEnabled() bool {
	return a != nil && strings.TrimSpace(a.ImageMCPToken) != ""
}

func (a *API) imageMCPBaseURL() string {
	raw := ""
	if a != nil {
		raw = strings.TrimSpace(a.ImageMCPURL)
	}
	if raw == "" {
		raw = DefaultImageMCPURL
	}
	return strings.TrimRight(raw, "/")
}

func (a *API) imageMCPClient() *http.Client {
	if a != nil && a.ImageMCPClient != nil {
		return a.ImageMCPClient
	}
	return defaultNoProxyImageMCPClient
}

func (a *API) forwardImageMCPHeaders(dst, src *http.Request) {
	dst.Header.Set("Authorization", "Bearer "+strings.TrimSpace(a.ImageMCPToken))
	if src == nil {
		return
	}
	for _, h := range forwardedStudioHeaders {
		if v := strings.TrimSpace(src.Header.Get(h)); v != "" {
			dst.Header.Set(h, v)
		}
	}
}

func sanitizeUpperErrorCode(raw string, fallback string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	s = nonCodeCharPattern.ReplaceAllString(s, "_")
	s = strings.Trim(s, "_")
	if s == "" || s[0] < 'A' || s[0] > 'Z' {
		return fallback
	}
	if len(s) > 64 {
		s = s[:64]
		s = strings.TrimRight(s, "_")
	}
	if !errorCodeRe.MatchString(s) {
		return fallback
	}
	return s
}

func normalizeImageMCPError(status int, body []byte) *server.Error {
	fallback := "CHANNEL_UNAVAILABLE"
	switch status {
	case http.StatusUnauthorized:
		fallback = "UNAUTHORIZED"
	case http.StatusForbidden:
		fallback = "ACCESS_DENIED"
	case http.StatusNotFound:
		fallback = "CALL_NOT_FOUND"
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		fallback = "INVALID_FIELD"
	}
	var doc map[string]any
	_ = json.Unmarshal(body, &doc)
	rawCode := ""
	for _, k := range []string{"code", "error_code", "error"} {
		if v, ok := doc[k].(string); ok && strings.TrimSpace(v) != "" {
			rawCode = v
			break
		}
		if nested, ok := doc[k].(map[string]any); ok {
			if v, ok := nested["code"].(string); ok && strings.TrimSpace(v) != "" {
				rawCode = v
				break
			}
		}
	}
	code := sanitizeUpperErrorCode(rawCode, fallback)
	outStatus := status
	if outStatus == http.StatusBadRequest {
		outStatus = http.StatusUnprocessableEntity
	} else if outStatus >= 500 || outStatus < 400 {
		outStatus = http.StatusConflict
	}
	return &server.Error{Code: code, Status: outStatus}
}

func (a *API) doImageMCPJSON(srcReq *http.Request, method, endpointPath string, reqPayload any, out any) error {
	var bodyReader io.Reader
	if reqPayload != nil {
		b, err := json.Marshal(reqPayload)
		if err != nil {
			return &server.Error{Code: "INVALID_FIELD", Status: http.StatusUnprocessableEntity}
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(srcReq.Context(), method, a.imageMCPBaseURL()+endpointPath, bodyReader)
	if err != nil {
		return &server.Error{Code: "CHANNEL_UNAVAILABLE", Status: http.StatusConflict}
	}
	a.forwardImageMCPHeaders(req, srcReq)
	if reqPayload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.imageMCPClient().Do(req)
	if err != nil {
		return &server.Error{Code: "CHANNEL_UNAVAILABLE", Status: http.StatusConflict}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return &server.Error{Code: "CHANNEL_UNAVAILABLE", Status: http.StatusConflict}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return normalizeImageMCPError(resp.StatusCode, raw)
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return &server.Error{Code: "CHANNEL_UNAVAILABLE", Status: http.StatusConflict}
		}
	}
	return nil
}

type imageMCPTaskDoc struct {
	TaskID             string           `json:"task_id"`
	ProjectID          string           `json:"project_id"`
	IdempotencyKey     string           `json:"idempotency_key"`
	Engine             string           `json:"engine"`
	Model              string           `json:"model"`
	Status             string           `json:"status"`
	Phase              string           `json:"phase"`
	NeedsAttention     bool             `json:"needs_attention"`
	PromptPreview      string           `json:"prompt_preview"`
	Title              string           `json:"title"`
	CreatedAt          string           `json:"created_at"`
	ArtifactID         string           `json:"artifact_id"`
	ReceivedCount      int              `json:"received_count"`
	Error              string           `json:"error"`
	ErrorCode          string           `json:"error_code"`
	ChannelCallID      string           `json:"channel_call_id"`
	ProviderResponseID string           `json:"provider_response_id"`
	OutputWidth        int              `json:"outputWidth"`
	OutputHeight       int              `json:"outputHeight"`
	OutputMediaType    string           `json:"outputMediaType"`
	OutputSha256       string           `json:"outputSha256"`
	Media              map[string]any   `json:"media"`
	RequestParams      map[string]any   `json:"request_params"`
	Metadata           map[string]any   `json:"metadata"`
	Outputs            []map[string]any `json:"outputs"`
}

type imageMCPCleanupCandidate struct {
	TaskID    string `json:"task_id"`
	ProjectID string `json:"project_id"`
	Status    string `json:"status"`
	Phase     string `json:"phase"`
}

type imageMCPQueryResponse struct {
	Tasks             []imageMCPTaskDoc          `json:"tasks"`
	CleanupCandidates []imageMCPCleanupCandidate `json:"cleanup_candidates"`
	Total             int                        `json:"total"`
	HasMore           bool                       `json:"has_more"`
}

type localCallMeta struct {
	CallID        string
	DomainTaskID  string
	AccountID     string
	AccountLabel  string
	Speed         string
	ProviderJobID string
	Source        string
}

func (a *API) loadLocalCallEnrichment(r *http.Request) (map[string]localCallMeta, map[string]localCallMeta, map[string]string) {
	byDomain := map[string]localCallMeta{}
	byCall := map[string]localCallMeta{}
	acctLabels := map[string]string{}
	if a.Store == nil || a.Store.DB == nil {
		return byDomain, byCall, acctLabels
	}
	if aRows, err := a.Store.DB.QueryContext(r.Context(), "SELECT id,label FROM accounts"); err == nil {
		for aRows.Next() {
			var id, label string
			if aRows.Scan(&id, &label) == nil {
				acctLabels[id] = label
			}
		}
		aRows.Close()
	}
	rows, err := a.Store.DB.QueryContext(
		r.Context(),
		"SELECT c.domain_task_id,c.call_id,a.id,a.label,c.speed,c.provider_job_id,c.source FROM calls c JOIN accounts a ON a.id=c.account_id",
	)
	if err != nil {
		return byDomain, byCall, acctLabels
	}
	defer rows.Close()
	for rows.Next() {
		var m localCallMeta
		if err := rows.Scan(&m.DomainTaskID, &m.CallID, &m.AccountID, &m.AccountLabel, &m.Speed, &m.ProviderJobID, &m.Source); err != nil {
			continue
		}
		if m.DomainTaskID != "" {
			byDomain[m.DomainTaskID] = m
		}
		if m.CallID != "" {
			byCall[m.CallID] = m
		}
	}
	return byDomain, byCall, acctLabels
}

func (a *API) inferImageMCPProjectID(r *http.Request) string {
	var resp imageMCPQueryResponse
	if err := a.doImageMCPJSON(r, http.MethodPost, "/api/tasks/query", map[string]any{"limit": 10}, &resp); err == nil {
		for _, t := range resp.Tasks {
			if pid := strings.TrimSpace(t.ProjectID); pid != "" {
				return pid
			}
		}
	}
	if a.Store != nil && a.Store.DB != nil {
		var pid string
		err := a.Store.DB.QueryRowContext(
			r.Context(),
			"SELECT project_id FROM calls WHERE project_id<>'' AND project_id<>'studio-workbench' ORDER BY created_at DESC LIMIT 1",
		).Scan(&pid)
		if err == nil && strings.TrimSpace(pid) != "" {
			return strings.TrimSpace(pid)
		}
	}
	return "default"
}

func stringFromMap(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func intFromAny(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		if parsed, err := n.Int64(); err == nil {
			return int(parsed), true
		}
	}
	return 0, false
}

func deriveCapabilityID(modelID, mode string) string {
	action := "generate"
	if mode == "edit" {
		action = "edit"
	}
	switch modelID {
	case "midjourney-v8.2":
		return "mj.v8_2." + action
	case "midjourney-niji-8":
		return "mj.niji_8." + action
	default:
		return "mj.v9.generate"
	}
}

type candidateOutputSpec struct {
	ArtifactID string
	SHA256     string
	MIME       string
	Width      int
	Height     int
	SortIdx    int
	OrderPos   int
}

func extractCandidatesFromMeta(meta map[string]any) []candidateOutputSpec {
	if meta == nil {
		return nil
	}
	raw, ok := meta["candidates"].([]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	specs := make([]candidateOutputSpec, 0, len(raw))
	for pos, item := range raw {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		aid := stringFromMap(obj, "artifact_id")
		if aid == "" {
			continue
		}
		sortIdx := pos
		if idx, ok := intFromAny(obj["candidate_index"]); ok {
			sortIdx = idx
		} else if idx, ok := intFromAny(obj["index"]); ok && idx > 0 {
			sortIdx = idx - 1
		}
		w, _ := intFromAny(obj["width"])
		h, _ := intFromAny(obj["height"])
		mime := stringFromMap(obj, "mime", "media_type")
		sha := stringFromMap(obj, "sha256")
		specs = append(specs, candidateOutputSpec{
			ArtifactID: aid,
			SHA256:     sha,
			MIME:       mime,
			Width:      w,
			Height:     h,
			SortIdx:    sortIdx,
			OrderPos:   pos,
		})
	}
	sort.SliceStable(specs, func(i, j int) bool {
		if specs[i].SortIdx != specs[j].SortIdx {
			return specs[i].SortIdx < specs[j].SortIdx
		}
		return specs[i].OrderPos < specs[j].OrderPos
	})
	return specs
}

func extractExtraIDsFromMeta(meta map[string]any) []string {
	if meta == nil {
		return nil
	}
	raw, ok := meta["extra_artifact_ids"].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func extractImageMCPTaskOutputs(t imageMCPTaskDoc) []map[string]any {
	defaultMIME := strings.TrimSpace(t.OutputMediaType)
	if defaultMIME == "" {
		defaultMIME = stringFromMap(t.Media, "media_type", "mime")
	}
	if defaultMIME == "" {
		defaultMIME = "image/png"
	}
	defaultW := t.OutputWidth
	if defaultW == 0 {
		defaultW, _ = intFromAny(t.Media["width"])
	}
	defaultH := t.OutputHeight
	if defaultH == 0 {
		defaultH, _ = intFromAny(t.Media["height"])
	}
	defaultSHA := strings.TrimSpace(t.OutputSha256)
	if defaultSHA == "" {
		defaultSHA = stringFromMap(t.Media, "sha256")
	}

	var reqMeta map[string]any
	if t.RequestParams != nil {
		reqMeta, _ = t.RequestParams["metadata"].(map[string]any)
	}

	seen := map[string]bool{}
	ordered := make([]candidateOutputSpec, 0, 4)
	addSpec := func(spec candidateOutputSpec) {
		aid := strings.TrimSpace(spec.ArtifactID)
		if aid == "" || seen[aid] {
			return
		}
		seen[aid] = true
		if spec.MIME == "" {
			spec.MIME = defaultMIME
		}
		if spec.Width == 0 {
			spec.Width = defaultW
		}
		if spec.Height == 0 {
			spec.Height = defaultH
		}
		ordered = append(ordered, spec)
	}

	// 1. Direct outputs array (e.g. GET /api/tasks/{id} or full task doc)
	for _, outObj := range t.Outputs {
		aid := stringFromMap(outObj, "artifact_id")
		w, _ := intFromAny(outObj["width"])
		h, _ := intFromAny(outObj["height"])
		addSpec(candidateOutputSpec{
			ArtifactID: aid,
			SHA256:     stringFromMap(outObj, "sha256"),
			MIME:       stringFromMap(outObj, "media_type", "mime"),
			Width:      w,
			Height:     h,
		})
	}

	// 2. Primary artifact_id occupies slot 0 when present (matching Image MCP ordering contract)
	primaryID := strings.TrimSpace(t.ArtifactID)
	metaCands := append(extractCandidatesFromMeta(t.Metadata), extractCandidatesFromMeta(reqMeta)...)
	if primaryID != "" && !seen[primaryID] {
		matched := candidateOutputSpec{ArtifactID: primaryID, SHA256: defaultSHA, MIME: defaultMIME, Width: defaultW, Height: defaultH}
		for _, c := range metaCands {
			if c.ArtifactID == primaryID {
				if c.SHA256 != "" {
					matched.SHA256 = c.SHA256
				}
				if c.MIME != "" {
					matched.MIME = c.MIME
				}
				if c.Width > 0 {
					matched.Width = c.Width
				}
				if c.Height > 0 {
					matched.Height = c.Height
				}
				break
			}
		}
		addSpec(matched)
	}

	// 3. metadata.candidates (from top-level metadata or request_params.metadata)
	for _, c := range metaCands {
		addSpec(c)
	}

	// 4. extra_artifact_ids fallback
	for _, aid := range extractExtraIDsFromMeta(t.Metadata) {
		addSpec(candidateOutputSpec{ArtifactID: aid})
	}
	for _, aid := range extractExtraIDsFromMeta(reqMeta) {
		addSpec(candidateOutputSpec{ArtifactID: aid})
	}

	outputs := make([]map[string]any, 0, 4)
	for i, spec := range ordered {
		if i >= 4 {
			break
		}
		outputs = append(outputs, map[string]any{
			"index":       i + 1,
			"kind":        "candidate",
			"artifact_id": spec.ArtifactID,
			"sha256":      spec.SHA256,
			"mime":        spec.MIME,
			"width":       spec.Width,
			"height":      spec.Height,
		})
	}

	// If task reports more received outputs than inline IDs, pad slots up to 4 so /v1/calls/media resolves on demand.
	targetCount := t.ReceivedCount
	if targetCount > 4 {
		targetCount = 4
	}
	for len(outputs) < targetCount {
		idx := len(outputs) + 1
		outputs = append(outputs, map[string]any{
			"index":       idx,
			"kind":        "candidate",
			"artifact_id": "",
			"sha256":      "",
			"mime":        defaultMIME,
			"width":       defaultW,
			"height":      defaultH,
		})
	}
	return outputs
}

func extractImageMCPTaskInputs(reqParams map[string]any) ([]map[string]any, []string) {
	if reqParams == nil {
		return []map[string]any{}, nil
	}
	var ids []string
	var roles []string
	if src := stringFromMap(reqParams, "source_artifact_id"); src != "" {
		ids = append(ids, src)
		roles = append(roles, "source")
	}
	if rawRefs, ok := reqParams["reference_artifact_ids"].([]any); ok {
		for _, v := range rawRefs {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				ids = append(ids, strings.TrimSpace(s))
				roles = append(roles, "image_prompt")
			}
		}
	}
	inputs := make([]map[string]any, 0, len(ids))
	for i, aid := range ids {
		if i >= 4 {
			break
		}
		inputs = append(inputs, map[string]any{
			"ordinal":     i,
			"index":       i + 1,
			"role":        roles[i],
			"artifact_id": aid,
			"mime":        "image/png",
		})
	}
	return inputs, ids
}

func summarizeImageMCPParams(reqParams map[string]any, mode, speed, source string) map[string]any {
	ar := stringFromMap(reqParams, "aspect_ratio", "ar")
	if ar == "" {
		ar = "1:1"
	}
	if source == "" {
		source = "image-mcp"
	}
	rawFlag := false
	thinkingFlag := false
	if reqParams != nil {
		rawFlag = reqParams["raw"] == true
		thinkingFlag = reqParams["thinking"] == true
	}
	out := map[string]any{
		"selected_model":   reqParams["selected_model"],
		"style_references": reqParams["style_references"],
		"mode":             mode,
		"source":           source,
		"aspect_ratio":     ar,
		"speed":            speed,
		"raw":              rawFlag,
		"thinking":         thinkingFlag,
	}
	if reqParams != nil {
		for _, numKey := range []string{"stylize", "weird", "chaos", "sw", "seed", "iw"} {
			if v, ok := reqParams[numKey]; ok && v != nil {
				out[numKey] = v
			}
		}
		if sref := stringFromMap(reqParams, "sref"); sref != "" {
			out["sref"] = sref
		}
		if no := stringFromMap(reqParams, "negative_prompt", "no"); no != "" {
			out["no"] = no
		}
		if per := stringFromMap(reqParams, "personalize"); per != "" {
			out["personalize"] = per
		}
		if reqParams["hd"] == true {
			out["hd"] = true
		}
		if reqParams["stealth"] == true {
			out["stealth"] = true
		}
	}
	return out
}

func (a *API) handleImageMCPCallsSearch(w http.ResponseWriter, r *http.Request, accountFilter, modelFilter, stateFilter, queryFilter string, limit, offset int) {
	requestedLimit := limit
	if requestedLimit <= 0 {
		requestedLimit = 100
	}
	if requestedLimit > 200 {
		requestedLimit = 200
	}
	hasLocalFilter := accountFilter != "" || modelFilter != "" || (stateFilter != "" && stateFilter != "all") || queryFilter != "" || offset > 0
	pageLimit := requestedLimit
	if hasLocalFilter && pageLimit < 100 {
		pageLimit = 100
	}
	firstPageLimit := pageLimit
	if firstPageLimit > 100 {
		firstPageLimit = 100
	}

	var firstResp imageMCPQueryResponse
	err := a.doImageMCPJSON(r, http.MethodPost, "/api/tasks/query", map[string]any{
		"engine":          "midjourney",
		"limit":           firstPageLimit,
		"cleanup_summary": true,
	}, &firstResp)
	if err != nil {
		server.WriteError(w, err, true)
		return
	}

	allTasks := append([]imageMCPTaskDoc(nil), firstResp.Tasks...)
	needTotal := offset + requestedLimit
	if firstResp.HasMore && (needTotal > 100 || hasLocalFilter) {
		secondLimit := 100
		if !hasLocalFilter && needTotal-100 < 100 && needTotal > 100 {
			secondLimit = needTotal - 100
		}
		var secondResp imageMCPQueryResponse
		if err2 := a.doImageMCPJSON(r, http.MethodPost, "/api/tasks/query", map[string]any{
			"engine": "midjourney",
			"limit":  secondLimit,
			"offset": 100,
		}, &secondResp); err2 == nil {
			allTasks = append(allTasks, secondResp.Tasks...)
		}
	}

	cleanupMap := map[string]imageMCPCleanupCandidate{}
	hasCleanupList := firstResp.CleanupCandidates != nil
	for _, c := range firstResp.CleanupCandidates {
		if id := strings.TrimSpace(c.TaskID); id != "" {
			cleanupMap[id] = c
		}
	}

	byDomain, byCall, acctLabels := a.loadLocalCallEnrichment(r)
	now := time.Now().UTC()
	counts := map[string]int{}
	filteredItems := make([]any, 0, len(allTasks))
	defaultProjectID := ""
	qLower := strings.ToLower(strings.TrimSpace(queryFilter))

	for _, t := range allTasks {
		taskID := strings.TrimSpace(t.TaskID)
		if taskID == "" {
			continue
		}
		if defaultProjectID == "" && strings.TrimSpace(t.ProjectID) != "" {
			defaultProjectID = strings.TrimSpace(t.ProjectID)
		}
		reqP := t.RequestParams
		var reqMeta map[string]any
		if reqP != nil {
			reqMeta, _ = reqP["metadata"].(map[string]any)
		}

		channelCallID := strings.TrimSpace(t.ChannelCallID)
		if channelCallID == "" {
			channelCallID = stringFromMap(t.Metadata, "channel_call_id")
		}
		if channelCallID == "" {
			channelCallID = stringFromMap(reqMeta, "channel_call_id")
		}
		if channelCallID == "" {
			channelCallID = stringFromMap(reqP, "channel_call_id")
		}

		localMeta, matchedLocal := byDomain[taskID]
		if !matchedLocal && channelCallID != "" {
			localMeta, matchedLocal = byCall[channelCallID]
		}
		if !matchedLocal {
			localMeta, matchedLocal = byCall[taskID]
		}

		accountID := localMeta.AccountID
		if accountID == "" {
			accountID = stringFromMap(reqP, "channel_account_id")
		}
		if accountID == "" {
			accountID = "default"
		}
		accountLabel := localMeta.AccountLabel
		if accountLabel == "" {
			accountLabel = acctLabels[accountID]
		}
		if accountLabel == "" {
			accountLabel = "默认账号"
		}

		speed := strings.ToLower(strings.TrimSpace(localMeta.Speed))
		if speed == "" {
			speed = strings.ToLower(stringFromMap(reqP, "speed"))
		}
		if speed == "" {
			speed = "fast"
		}

		providerJobID := localMeta.ProviderJobID
		if providerJobID == "" {
			providerJobID = strings.TrimSpace(t.ProviderResponseID)
		}

		prompt := stringFromMap(reqP, "prompt")
		if prompt == "" {
			prompt = strings.TrimSpace(t.PromptPreview)
		}
		if prompt == "" {
			prompt = strings.TrimSpace(t.Title)
		}

		mode := strings.ToLower(stringFromMap(reqP, "action", "mode"))
		if mode != "edit" && mode != "generate" {
			if stringFromMap(reqP, "source_artifact_id") != "" {
				mode = "edit"
			} else {
				mode = "generate"
			}
		}

		modelID := strings.TrimSpace(t.Model)
		if modelID == "" {
			modelID = stringFromMap(reqP, "model")
		}
		if modelID == "" {
			modelID = "midjourney-v9"
		}
		capabilityID := deriveCapabilityID(modelID, mode)

		outputs := extractImageMCPTaskOutputs(t)
		_, inCleanup := cleanupMap[taskID]

		var state string
		var accepted *bool
		tVal, fVal := true, false
		switch strings.ToLower(strings.TrimSpace(t.Status)) {
		case "completed", "succeeded":
			state = "succeeded"
			accepted = &tVal
		case "failed", "canceled", "cancelled", "rejected":
			state = "failed"
			accepted = &fVal
		case "queued":
			if inCleanup {
				state = "acceptance_unknown"
			} else {
				state = "queued"
			}
		case "running", "submitting":
			if inCleanup || t.NeedsAttention || t.Phase == "submission_unknown" {
				state = "acceptance_unknown"
			} else {
				state = "running"
				accepted = &tVal
			}
		default:
			state = "running"
		}

		cleanupKind := ""
		if inCleanup {
			if state == "failed" {
				cleanupKind = "failed"
			} else {
				cleanupKind = "review"
			}
		} else if !hasCleanupList {
			cleanupKind = callCleanupKind(state, t.CreatedAt, 0, len(outputs), now)
		} else if state == "failed" && len(outputs) == 0 {
			cleanupKind = "failed"
		} else if state == "acceptance_unknown" {
			cleanupKind = "review"
		}

		if accountFilter != "" && accountID != accountFilter {
			continue
		}
		if modelFilter != "" && modelID != modelFilter {
			continue
		}
		counts[state]++

		switch stateFilter {
		case "", "all":
		case "active":
			if state != "queued" && state != "submitting" && state != "running" && state != "acceptance_unknown" {
				continue
			}
		case "review":
			if cleanupKind != "review" {
				continue
			}
		default:
			if state != stateFilter {
				continue
			}
		}

		if qLower != "" {
			hay := strings.ToLower(taskID + " " + prompt + " " + accountLabel)
			if !strings.Contains(hay, qLower) {
				continue
			}
		}

		reasonCode := strings.TrimSpace(t.ErrorCode)
		if reasonCode == "" && state != "succeeded" {
			reasonCode = strings.TrimSpace(t.Error)
		}

		inputs, _ := extractImageMCPTaskInputs(reqP)
		source := localMeta.Source
		if source == "" {
			source = "image-mcp"
		}

		orgID := ""
		if a.Store != nil {
			orgID = a.Store.Organization
		}
		callObj := map[string]any{
			"schema_version":  1,
			"call_id":         taskID,
			"organization_id": orgID,
			"project_id":      t.ProjectID,
			"domain_task_id":  taskID,
			"idempotency_key": t.IdempotencyKey,
			"account_id":      accountID,
			"capability_id":   capabilityID,
			"model_id":        modelID,
			"speed":           speed,
			"state":           state,
			"accepted":        accepted,
			"reason_code":     reasonCode,
			"provider_job_id": providerJobID,
			"outputs":         outputs,
			"revision":        1,
			"created_at":      t.CreatedAt,
		}

		filteredItems = append(filteredItems, map[string]any{
			"task_id":        taskID,
			"project_id":     t.ProjectID,
			"call":           callObj,
			"account_id":     accountID,
			"account_label":  accountLabel,
			"model_id":       modelID,
			"capability_id":  capabilityID,
			"speed":          speed,
			"created_at":     t.CreatedAt,
			"prompt":         prompt,
			"params":         summarizeImageMCPParams(reqP, mode, speed, source),
			"inputs":         inputs,
			"gallery_hidden": false,
			"cleanup_kind":   cleanupKind,
		})
	}

	if defaultProjectID == "" {
		defaultProjectID = a.inferImageMCPProjectID(r)
	}

	start := offset
	if start > len(filteredItems) {
		start = len(filteredItems)
	}
	end := start + requestedLimit
	if end > len(filteredItems) {
		end = len(filteredItems)
	}
	paged := filteredItems[start:end]

	server.JSON(w, http.StatusOK, map[string]any{
		"schema_version":     1,
		"default_project_id": defaultProjectID,
		"items":              paged,
		"state_counts":       counts,
	})
}

func (a *API) resolveImageMCPArtifactForCall(r *http.Request, taskID, kind string, idxPtr, indexPtr *int) (string, int, error) {
	if !safeImageMCPIDPattern.MatchString(taskID) {
		return "", 0, &server.Error{Code: "INVALID_FIELD", Status: http.StatusUnprocessableEntity}
	}
	var taskDoc imageMCPTaskDoc
	if err := a.doImageMCPJSON(r, http.MethodGet, "/api/tasks/"+url.PathEscape(taskID), nil, &taskDoc); err != nil {
		return "", 0, err
	}
	if kind == "input" {
		_, inIDs := extractImageMCPTaskInputs(taskDoc.RequestParams)
		if len(inIDs) == 0 {
			return "", 0, &server.Error{Code: "MEDIA_NOT_FOUND", Status: http.StatusNotFound}
		}
		pos := 0
		if indexPtr != nil {
			if *indexPtr < 0 || *indexPtr > 4 {
				return "", 0, &server.Error{Code: "INVALID_FIELD", Status: http.StatusUnprocessableEntity}
			}
			if *indexPtr >= 1 {
				pos = *indexPtr - 1
			}
		} else if idxPtr != nil {
			if *idxPtr < 0 || *idxPtr > 4 {
				return "", 0, &server.Error{Code: "INVALID_FIELD", Status: http.StatusUnprocessableEntity}
			}
			if *idxPtr < len(inIDs) {
				pos = *idxPtr
			} else if *idxPtr == len(inIDs) && *idxPtr >= 1 {
				pos = *idxPtr - 1
			} else {
				return "", 0, &server.Error{Code: "MEDIA_NOT_FOUND", Status: http.StatusNotFound}
			}
		}
		if pos < 0 || pos >= len(inIDs) {
			return "", 0, &server.Error{Code: "MEDIA_NOT_FOUND", Status: http.StatusNotFound}
		}
		return inIDs[pos], pos + 1, nil
	}

	outs := extractImageMCPTaskOutputs(taskDoc)
	requested := 1
	if indexPtr != nil {
		requested = *indexPtr
	} else if idxPtr != nil {
		requested = *idxPtr
	}
	if requested < 0 || requested > 4 {
		return "", 0, &server.Error{Code: "INVALID_FIELD", Status: http.StatusUnprocessableEntity}
	}
	if requested == 0 {
		requested = 1
	}
	pos := requested - 1
	if pos < 0 || pos >= len(outs) {
		return "", 0, &server.Error{Code: "MEDIA_NOT_FOUND", Status: http.StatusNotFound}
	}
	aid, _ := outs[pos]["artifact_id"].(string)
	aid = strings.TrimSpace(aid)
	if aid == "" {
		return "", 0, &server.Error{Code: "MEDIA_NOT_FOUND", Status: http.StatusNotFound}
	}
	return aid, requested, nil
}

func decodeBase64Flexible(raw string) ([]byte, error) {
	raw = strings.TrimSpace(raw)
	if b, err := base64.StdEncoding.DecodeString(raw); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(strings.TrimRight(raw, "="))
}

func (a *API) handleImageMCPMedia(w http.ResponseWriter, r *http.Request, callID, artifactID, kind string, idxPtr, indexPtr *int, thumb bool) {
	callID = strings.TrimSpace(callID)
	artifactID = strings.TrimSpace(artifactID)
	resolvedIdx := 1
	if indexPtr != nil && *indexPtr > 0 {
		resolvedIdx = *indexPtr
	} else if idxPtr != nil && *idxPtr > 0 {
		resolvedIdx = *idxPtr
	}

	if artifactID != "" {
		if !safeImageMCPIDPattern.MatchString(artifactID) {
			server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: http.StatusUnprocessableEntity}, true)
			return
		}
	} else {
		var err error
		artifactID, resolvedIdx, err = a.resolveImageMCPArtifactForCall(r, callID, kind, idxPtr, indexPtr)
		if err != nil {
			server.WriteError(w, err, true)
			return
		}
	}

	if thumb {
		var thumbResp struct {
			ArtifactID string `json:"artifact_id"`
			MediaType  string `json:"media_type"`
			DataB64    string `json:"data_b64"`
		}
		if err := a.doImageMCPJSON(r, http.MethodGet, "/api/artifacts/"+url.PathEscape(artifactID)+"/thumbnail/320", nil, &thumbResp); err != nil {
			server.WriteError(w, err, true)
			return
		}
		if strings.TrimSpace(thumbResp.DataB64) == "" {
			server.WriteError(w, &server.Error{Code: "MEDIA_NOT_FOUND", Status: http.StatusNotFound}, true)
			return
		}
		mimeType := strings.TrimSpace(thumbResp.MediaType)
		if mimeType == "" {
			mimeType = "image/webp"
		}
		outW, outH := 0, 0
		if rawThumb, err := decodeBase64Flexible(thumbResp.DataB64); err == nil {
			if info, err := media.Inspect(rawThumb); err == nil {
				outW, outH = info.Width, info.Height
			}
		}
		dataURL := "data:" + mimeType + ";base64," + strings.TrimSpace(thumbResp.DataB64)
		server.JSON(w, http.StatusOK, map[string]any{
			"schema_version": 1,
			"call_id":        callID,
			"artifact_id":    artifactID,
			"kind":           kind,
			"idx":            resolvedIdx,
			"mime":           mimeType,
			"mime_type":      mimeType,
			"width":          outW,
			"height":         outH,
			"data_url":       dataURL,
		})
		return
	}

	type chunkDoc struct {
		ArtifactID  string `json:"artifact_id"`
		MediaType   string `json:"media_type"`
		ChunkIndex  int    `json:"chunk_index"`
		TotalChunks int    `json:"total_chunks"`
		DataB64     string `json:"data_b64"`
	}
	var firstChunk chunkDoc
	if err := a.doImageMCPJSON(r, http.MethodGet, "/api/artifacts/"+url.PathEscape(artifactID)+"/chunk/0", nil, &firstChunk); err != nil {
		server.WriteError(w, err, true)
		return
	}
	firstBytes, err := decodeBase64Flexible(firstChunk.DataB64)
	if err != nil {
		server.WriteError(w, &server.Error{Code: "MEDIA_CORRUPT", Status: http.StatusConflict}, true)
		return
	}
	totalChunks := firstChunk.TotalChunks
	if totalChunks < 1 {
		totalChunks = 1
	}
	if totalChunks > 32 {
		server.WriteError(w, &server.Error{Code: "MEDIA_TOO_LARGE", Status: http.StatusUnprocessableEntity}, true)
		return
	}
	var assembled bytes.Buffer
	assembled.Write(firstBytes)
	for ci := 1; ci < totalChunks; ci++ {
		var nextChunk chunkDoc
		chunkPath := "/api/artifacts/" + url.PathEscape(artifactID) + "/chunk/" + strconv.Itoa(ci)
		if err := a.doImageMCPJSON(r, http.MethodGet, chunkPath, nil, &nextChunk); err != nil {
			server.WriteError(w, err, true)
			return
		}
		part, err := decodeBase64Flexible(nextChunk.DataB64)
		if err != nil {
			server.WriteError(w, &server.Error{Code: "MEDIA_CORRUPT", Status: http.StatusConflict}, true)
			return
		}
		assembled.Write(part)
	}

	raw := assembled.Bytes()
	info, inspectErr := media.Inspect(raw)
	if inspectErr != nil {
		info.MIME = strings.TrimSpace(firstChunk.MediaType)
		if info.MIME == "" {
			info.MIME = "image/png"
		}
	}

	const maxSSOTRawBytes = 2_800_000
	var (
		encoded []byte
		outMIME string
		outW    int
		outH    int
	)
	if len(raw) <= maxSSOTRawBytes && base64.StdEncoding.EncodedLen(len(raw))+512 < maxJSONMediaBytes {
		encoded, outMIME, outW, outH = raw, info.MIME, info.Width, info.Height
	} else {
		encoded, outMIME, outW, outH, err = encodeMediaBytes(raw, info, false)
		if err != nil {
			server.WriteError(w, err, true)
			return
		}
	}
	dataURL := "data:" + outMIME + ";base64," + base64.StdEncoding.EncodeToString(encoded)
	if len(dataURL)+256 >= maxJSONMediaBytes {
		server.WriteError(w, &server.Error{Code: "MEDIA_TOO_LARGE", Status: http.StatusUnprocessableEntity}, true)
		return
	}
	server.JSON(w, http.StatusOK, map[string]any{
		"schema_version": 1,
		"call_id":        callID,
		"artifact_id":    artifactID,
		"kind":           kind,
		"idx":            resolvedIdx,
		"mime":           outMIME,
		"mime_type":      outMIME,
		"width":          outW,
		"height":         outH,
		"data_url":       dataURL,
	})
}

func extFromImageMIME(mime string) string {
	switch mime {
	case "image/jpeg":
		return "jpg"
	case "image/webp":
		return "webp"
	default:
		return "png"
	}
}

type uploadedImageMCPArtifact struct {
	ArtifactID string
	ProjectID  string
	SHA256     string
	MIME       string
	Width      int
	Height     int
}

func (a *API) uploadImageMCPArtifact(srcReq *http.Request, projectID, filename string, raw []byte, info media.Output) (uploadedImageMCPArtifact, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		projectID = a.inferImageMCPProjectID(srcReq)
	}
	filename = strings.TrimSpace(filename)
	if filename == "" {
		filename = "upload." + extFromImageMIME(info.MIME)
	} else {
		filename = filepath.Base(filename)
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("project_id", projectID); err != nil {
		return uploadedImageMCPArtifact{}, &server.Error{Code: "INVALID_FIELD", Status: http.StatusUnprocessableEntity}
	}
	partHeader := make(textproto.MIMEHeader)
	safeName := strings.NewReplacer(`\`, "_", `"`, "_").Replace(filename)
	partHeader.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, safeName))
	partHeader.Set("Content-Type", info.MIME)
	part, err := mw.CreatePart(partHeader)
	if err != nil {
		return uploadedImageMCPArtifact{}, &server.Error{Code: "INVALID_FIELD", Status: http.StatusUnprocessableEntity}
	}
	if _, err := part.Write(raw); err != nil {
		return uploadedImageMCPArtifact{}, &server.Error{Code: "INVALID_FIELD", Status: http.StatusUnprocessableEntity}
	}
	if err := mw.Close(); err != nil {
		return uploadedImageMCPArtifact{}, &server.Error{Code: "INVALID_FIELD", Status: http.StatusUnprocessableEntity}
	}

	req, err := http.NewRequestWithContext(srcReq.Context(), http.MethodPost, a.imageMCPBaseURL()+"/api/artifacts/upload", &body)
	if err != nil {
		return uploadedImageMCPArtifact{}, &server.Error{Code: "CHANNEL_UNAVAILABLE", Status: http.StatusConflict}
	}
	a.forwardImageMCPHeaders(req, srcReq)
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := a.imageMCPClient().Do(req)
	if err != nil {
		return uploadedImageMCPArtifact{}, &server.Error{Code: "CHANNEL_UNAVAILABLE", Status: http.StatusConflict}
	}
	defer resp.Body.Close()
	respRaw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return uploadedImageMCPArtifact{}, &server.Error{Code: "CHANNEL_UNAVAILABLE", Status: http.StatusConflict}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return uploadedImageMCPArtifact{}, normalizeImageMCPError(resp.StatusCode, respRaw)
	}

	var uploadDoc struct {
		ProjectID string `json:"project_id"`
		Artifact  struct {
			ArtifactID string         `json:"artifact_id"`
			SHA256     string         `json:"sha256"`
			MediaType  string         `json:"media_type"`
			Metadata   map[string]any `json:"metadata"`
		} `json:"artifact"`
	}
	if err := json.Unmarshal(respRaw, &uploadDoc); err != nil || strings.TrimSpace(uploadDoc.Artifact.ArtifactID) == "" {
		return uploadedImageMCPArtifact{}, &server.Error{Code: "CHANNEL_UNAVAILABLE", Status: http.StatusConflict}
	}

	shaHex := strings.TrimSpace(uploadDoc.Artifact.SHA256)
	if shaHex == "" {
		sum := sha256.Sum256(raw)
		shaHex = hex.EncodeToString(sum[:])
	}
	mimeType := strings.TrimSpace(uploadDoc.Artifact.MediaType)
	if mimeType == "" {
		mimeType = info.MIME
	}
	w, h := info.Width, info.Height
	if mwVal, ok := intFromAny(uploadDoc.Artifact.Metadata["width"]); ok && mwVal > 0 {
		w = mwVal
	}
	if mhVal, ok := intFromAny(uploadDoc.Artifact.Metadata["height"]); ok && mhVal > 0 {
		h = mhVal
	}
	usedProj := strings.TrimSpace(uploadDoc.ProjectID)
	if usedProj == "" {
		usedProj = projectID
	}
	return uploadedImageMCPArtifact{
		ArtifactID: strings.TrimSpace(uploadDoc.Artifact.ArtifactID),
		ProjectID:  usedProj,
		SHA256:     shaHex,
		MIME:       mimeType,
		Width:      w,
		Height:     h,
	}, nil
}

func (a *API) handleImageMCPCleanup(w http.ResponseWriter, r *http.Request, items []cleanupRequestItem) {
	cleanUnknown := false
	cleanFailed := false
	taskIDs := make([]string, 0, len(items))
	for _, it := range items {
		if it.Kind == "review" {
			cleanUnknown = true
		}
		if it.Kind == "failed" {
			cleanFailed = true
		}
		taskIDs = append(taskIDs, it.CallID)
	}
	var resp struct {
		Recovered           *int `json:"recovered"`
		Removed             *int `json:"removed"`
		Kept                *int `json:"kept"`
		RecoveredCount      int  `json:"recovered_count"`
		CleanedUnknownCount int  `json:"cleaned_unknown_count"`
		CleanedFailedCount  int  `json:"cleaned_failed_count"`
	}
	if err := a.doImageMCPJSON(r, http.MethodPost, "/api/tasks/cleanup", map[string]any{
		"engine":        "midjourney",
		"clean_unknown": cleanUnknown,
		"clean_failed":  cleanFailed,
		"task_ids":      taskIDs,
	}, &resp); err != nil {
		server.WriteError(w, err, true)
		return
	}
	recovered := resp.RecoveredCount
	if resp.Recovered != nil {
		recovered = *resp.Recovered
	}
	removed := resp.CleanedUnknownCount + resp.CleanedFailedCount
	if resp.Removed != nil {
		removed = *resp.Removed
	}
	kept := len(taskIDs) - recovered - removed
	if kept < 0 {
		kept = 0
	}
	if resp.Kept != nil {
		kept = *resp.Kept
	}
	server.JSON(w, http.StatusOK, map[string]any{
		"schema_version": 1,
		"recovered":      recovered,
		"removed":        removed,
		"kept":           kept,
	})
}

func (a *API) resolveSubmitArtifactIDs(r *http.Request, projectID string, directIDs []string, inputs []submitInputItem) ([]string, error) {
	ids := make([]string, 0, len(directIDs)+len(inputs))
	for _, rawID := range directIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if !safeImageMCPIDPattern.MatchString(id) {
			return nil, &server.Error{Code: "INVALID_FIELD", Status: http.StatusUnprocessableEntity}
		}
		ids = append(ids, id)
	}
	for _, in := range inputs {
		sources := 0
		if strings.TrimSpace(in.ArtifactID) != "" {
			sources++
		}
		if strings.TrimSpace(in.InputID) != "" {
			sources++
		}
		if strings.TrimSpace(in.SourceCallID) != "" {
			sources++
		}
		if strings.TrimSpace(in.DataURL) != "" {
			sources++
		}
		if sources != 1 {
			return nil, &server.Error{Code: "INVALID_FIELD", Status: http.StatusUnprocessableEntity}
		}

		switch {
		case strings.TrimSpace(in.ArtifactID) != "":
			aid := strings.TrimSpace(in.ArtifactID)
			if !safeImageMCPIDPattern.MatchString(aid) {
				return nil, &server.Error{Code: "INVALID_FIELD", Status: http.StatusUnprocessableEntity}
			}
			ids = append(ids, aid)

		case strings.TrimSpace(in.InputID) != "":
			id := strings.TrimSpace(in.InputID)
			if stagedIDPattern.MatchString(id) {
				root, err := a.dataRoot()
				if err != nil {
					return nil, err
				}
				p, err := ensureRegularInsideRoot(root, filepath.Join(root, "staged_inputs", id))
				if err != nil {
					if errors.Is(err, os.ErrNotExist) {
						return nil, &server.Error{Code: "INPUT_NOT_FOUND", Status: http.StatusNotFound}
					}
					return nil, err
				}
				imgBytes, err := os.ReadFile(p)
				if err != nil {
					return nil, &server.Error{Code: "INPUT_NOT_FOUND", Status: http.StatusNotFound}
				}
				info, err := media.Inspect(imgBytes)
				if err != nil {
					return nil, &server.Error{Code: "INVALID_FIELD", Status: http.StatusUnprocessableEntity}
				}
				up, err := a.uploadImageMCPArtifact(r, projectID, "", imgBytes, info)
				if err != nil {
					return nil, err
				}
				ids = append(ids, up.ArtifactID)
			} else {
				if !safeImageMCPIDPattern.MatchString(id) {
					return nil, &server.Error{Code: "INVALID_FIELD", Status: http.StatusUnprocessableEntity}
				}
				ids = append(ids, id)
			}

		case strings.TrimSpace(in.SourceCallID) != "":
			srcID := strings.TrimSpace(in.SourceCallID)
			outIdx := in.OutputIdx
			if outIdx == 0 {
				outIdx = 1
			}
			if callIDPattern.MatchString(srcID) {
				root, err := a.dataRoot()
				if err != nil {
					return nil, err
				}
				imgBytes, info, _, err := a.readCallOutputBytes(r, root, srcID, outIdx)
				if err != nil {
					return nil, err
				}
				up, err := a.uploadImageMCPArtifact(r, projectID, "", imgBytes, info)
				if err != nil {
					return nil, err
				}
				ids = append(ids, up.ArtifactID)
			} else {
				aid, _, err := a.resolveImageMCPArtifactForCall(r, srcID, "output", nil, &outIdx)
				if err != nil {
					return nil, err
				}
				ids = append(ids, aid)
			}

		default:
			imgBytes, info, err := parseImageDataURL(in.DataURL)
			if err != nil {
				return nil, &server.Error{Code: "INVALID_FIELD", Status: http.StatusUnprocessableEntity}
			}
			up, err := a.uploadImageMCPArtifact(r, projectID, "", imgBytes, info)
			if err != nil {
				return nil, err
			}
			ids = append(ids, up.ArtifactID)
		}
	}
	return ids, nil
}

func (a *API) handleImageMCPSubmit(w http.ResponseWriter, r *http.Request, opID, rawProjectID, accountID, modelID, mode, prompt, capabilityID string, params submitParamsPayload, inputIDs []string, inputs []submitInputItem) {
	projectID := strings.TrimSpace(rawProjectID)
	if projectID == "" {
		projectID = a.inferImageMCPProjectID(r)
	}

	resolvedIDs, err := a.resolveSubmitArtifactIDs(r, projectID, inputIDs, inputs)
	if err != nil {
		writeStudioSubmitError(w, err)
		return
	}
	if mode == "edit" && (len(resolvedIDs) < 1 || len(resolvedIDs) > 4) {
		server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: http.StatusUnprocessableEntity}, true)
		return
	}
	if len(resolvedIDs) > 4 {
		server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: http.StatusUnprocessableEntity}, true)
		return
	}

	speed := strings.ToLower(strings.TrimSpace(params.Speed))
	if speed == "" {
		speed = "fast"
	}
	payload := map[string]any{
		"engine":          "midjourney",
		"project_id":      projectID,
		"idempotency_key": opID,
		"model":           modelID,
		"action":          mode,
		"prompt":          prompt,
		"speed":           speed,
		"raw":             params.Raw,
	}
	if ar := strings.TrimSpace(params.AspectRatio); ar != "" {
		payload["aspect_ratio"] = ar
	}
	if params.SelectedModel != "" {
		payload["selected_model"] = params.SelectedModel
	}
	if params.Thinking {
		payload["thinking"] = true
	}
	if params.HD {
		payload["hd"] = true
	}
	if params.Stealth {
		payload["stealth"] = true
	}
	if params.IW != nil {
		payload["iw"] = *params.IW
	}
	if params.Stylize != nil {
		payload["stylize"] = *params.Stylize
	}
	if params.Chaos != nil {
		payload["chaos"] = *params.Chaos
	}
	if params.Weird != nil && *params.Weird > 0 {
		payload["weird"] = *params.Weird
	}
	if params.Seed != nil {
		payload["seed"] = *params.Seed
	}
	if len(params.StyleReferences) > 0 {
		payload["style_references"] = params.StyleReferences
	}
	if sref := strings.TrimSpace(params.Sref); sref != "" {
		payload["sref"] = sref
		if params.Sw != nil {
			payload["sw"] = *params.Sw
		}
	} else if params.Sw != nil && *params.Sw != 100 {
		payload["sw"] = *params.Sw
	}
	if no := strings.TrimSpace(params.No); no != "" {
		payload["negative_prompt"] = no
	}
	if per := strings.TrimSpace(params.Personalize); per != "" {
		payload["personalize"] = per
	}
	acct := strings.TrimSpace(accountID)
	if acct != "" && acct != "auto" {
		payload["channel_account_id"] = acct
	}
	if mode == "edit" && len(resolvedIDs) > 0 {
		payload["source_artifact_id"] = resolvedIDs[0]
		if len(resolvedIDs) > 1 {
			payload["reference_artifact_ids"] = resolvedIDs[1:]
		}
	} else if len(resolvedIDs) > 0 {
		payload["reference_artifact_ids"] = resolvedIDs
	}

	var taskResp imageMCPTaskDoc
	if err := a.doImageMCPJSON(r, http.MethodPost, "/api/tasks", payload, &taskResp); err != nil {
		writeStudioSubmitError(w, err)
		return
	}

	taskID := strings.TrimSpace(taskResp.TaskID)
	if taskID == "" {
		server.WriteError(w, &server.Error{Code: "CHANNEL_UNAVAILABLE", Status: http.StatusConflict}, true)
		return
	}
	state := "queued"
	switch strings.ToLower(strings.TrimSpace(taskResp.Status)) {
	case "completed", "succeeded":
		state = "succeeded"
	case "running":
		state = "running"
	case "failed", "canceled", "cancelled":
		state = "failed"
	}
	createdAt := strings.TrimSpace(taskResp.CreatedAt)
	if createdAt == "" {
		createdAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	resolvedAcct := acct
	if resolvedAcct == "" || resolvedAcct == "auto" {
		resolvedAcct = "default"
	}
	orgID := ""
	if a.Store != nil {
		orgID = a.Store.Organization
	}
	usedProject := strings.TrimSpace(taskResp.ProjectID)
	if usedProject == "" {
		usedProject = projectID
	}

	server.JSON(w, http.StatusOK, map[string]any{
		"schema_version": 1,
		"task_id":        taskID,
		"project_id":     usedProject,
		"call": map[string]any{
			"schema_version":  1,
			"call_id":         taskID,
			"organization_id": orgID,
			"project_id":      usedProject,
			"domain_task_id":  taskID,
			"idempotency_key": opID,
			"account_id":      resolvedAcct,
			"capability_id":   capabilityID,
			"model_id":        modelID,
			"speed":           speed,
			"state":           state,
			"accepted":        nil,
			"reason_code":     "",
			"provider_job_id": "",
			"outputs":         []any{},
			"revision":        1,
			"created_at":      createdAt,
		},
	})
}
