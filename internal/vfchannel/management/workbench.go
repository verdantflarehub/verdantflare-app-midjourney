package management

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ehmo/mj/internal/vfchannel/media"
	"github.com/ehmo/mj/internal/vfchannel/server"
	"github.com/ehmo/mj/internal/vfchannel/store"
)

const (
	maxRawMediaBytes  = 2_650_000
	maxJSONMediaBytes = 3_600_000
	stagedInputTTL    = 2 * time.Hour
)

var (
	stagedIDPattern = regexp.MustCompile(`^in_[0-9a-f]{16}$`)
	callIDPattern   = regexp.MustCompile(`^call_[0-9a-f]+$`)
	errorCodeRe     = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
)

func (a *API) dataRoot() (string, error) {
	if a.Root != "" {
		return a.Root, nil
	}
	if a.Service != nil && a.Service.Root != "" {
		return a.Service.Root, nil
	}
	return "", &server.Error{Code: "STORAGE_UNAVAILABLE", Status: 409}
}

func ensureRegularInsideRoot(root, target string) (string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", &server.Error{Code: "INVALID_FIELD", Status: 422}
	}
	st, err := os.Lstat(absTarget)
	if err != nil || !st.Mode().IsRegular() {
		return "", os.ErrNotExist
	}
	return absTarget, nil
}

func parseImageDataURL(raw string) ([]byte, media.Output, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "data:image/") {
		return nil, media.Output{}, errors.New("invalid data url")
	}
	header, payload, ok := strings.Cut(raw, ";base64,")
	if !ok || payload == "" {
		return nil, media.Output{}, errors.New("invalid base64 data url")
	}
	declared := strings.ToLower(strings.TrimPrefix(header, "data:"))
	if declared == "image/jpg" {
		declared = "image/jpeg"
	}
	if declared != "image/png" && declared != "image/jpeg" && declared != "image/webp" {
		return nil, media.Output{}, errors.New("unsupported mime")
	}
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(payload, "="))
		if err != nil {
			return nil, media.Output{}, err
		}
	}
	info, err := media.Inspect(decoded)
	if err != nil || info.MIME != declared {
		return nil, media.Output{}, errors.New("image header mismatch")
	}
	return decoded, info, nil
}

func cleanExpiredStagedInputs(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := now.Add(-stagedInputTTL)
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		st, err := entry.Info()
		if err != nil {
			continue
		}
		if st.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

func resizeMaxEdge(src image.Image, maxEdge int) image.Image {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 || (sw <= maxEdge && sh <= maxEdge) {
		return src
	}
	dstW, dstH := sw, sh
	if sw >= sh {
		dstW = maxEdge
		dstH = (sh*maxEdge + sw/2) / sw
	} else {
		dstH = maxEdge
		dstW = (sw*maxEdge + sh/2) / sh
	}
	if dstW < 1 {
		dstW = 1
	}
	if dstH < 1 {
		dstH = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	for y := 0; y < dstH; y++ {
		sy := b.Min.Y + (y*sh)/dstH
		for x := 0; x < dstW; x++ {
			sx := b.Min.X + (x*sw)/dstW
			c := color.RGBAModel.Convert(src.At(sx, sy)).(color.RGBA)
			dst.SetRGBA(x, y, c)
		}
	}
	return dst
}

func flattenOntoDarkCanvas(src image.Image) image.Image {
	if _, ok := src.(*image.YCbCr); ok {
		return src
	}
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			r, g, bl, al := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			if al == 0xffff {
				dst.SetRGBA(x, y, color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(bl >> 8), A: 255})
				continue
			}
			inv := uint32(0xffff - al)
			bgR, bgG, bgB := uint32(17)*257, uint32(22)*257, uint32(19)*257
			outR := (r + (bgR*inv)/0xffff) >> 8
			outG := (g + (bgG*inv)/0xffff) >> 8
			outB := (bl + (bgB*inv)/0xffff) >> 8
			dst.SetRGBA(x, y, color.RGBA{R: uint8(outR), G: uint8(outG), B: uint8(outB), A: 255})
		}
	}
	return dst
}

func encodeMediaBytes(raw []byte, info media.Output, thumb bool) ([]byte, string, int, int, error) {
	if !thumb && len(raw) <= maxRawMediaBytes {
		return raw, info.MIME, info.Width, info.Height, nil
	}
	if info.MIME == "image/webp" {
		if len(raw) <= maxRawMediaBytes {
			return raw, info.MIME, info.Width, info.Height, nil
		}
		return nil, "", 0, 0, &server.Error{Code: "MEDIA_TOO_LARGE", Status: 422}
	}
	decoded, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, "", 0, 0, &server.Error{Code: "MEDIA_CORRUPT", Status: 409}
	}
	if thumb {
		scaled := flattenOntoDarkCanvas(resizeMaxEdge(decoded, 480))
		var buf bytes.Buffer
		if err = jpeg.Encode(&buf, scaled, &jpeg.Options{Quality: 80}); err != nil {
			return nil, "", 0, 0, err
		}
		b := scaled.Bounds()
		return buf.Bytes(), "image/jpeg", b.Dx(), b.Dy(), nil
	}
	flat := flattenOntoDarkCanvas(decoded)
	for _, q := range []int{92, 82, 72} {
		var buf bytes.Buffer
		if err = jpeg.Encode(&buf, flat, &jpeg.Options{Quality: q}); err != nil {
			return nil, "", 0, 0, err
		}
		if buf.Len() <= maxRawMediaBytes {
			b := flat.Bounds()
			return buf.Bytes(), "image/jpeg", b.Dx(), b.Dy(), nil
		}
	}
	for _, edge := range []int{2048, 1600, 1200, 800} {
		scaled := resizeMaxEdge(flat, edge)
		var buf bytes.Buffer
		if err = jpeg.Encode(&buf, scaled, &jpeg.Options{Quality: 80}); err != nil {
			return nil, "", 0, 0, err
		}
		if buf.Len() <= maxRawMediaBytes {
			b := scaled.Bounds()
			return buf.Bytes(), "image/jpeg", b.Dx(), b.Dy(), nil
		}
	}
	return nil, "", 0, 0, &server.Error{Code: "MEDIA_TOO_LARGE", Status: 422}
}

func writeStudioSubmitError(w http.ResponseWriter, err error) {
	var se *server.Error
	if errors.As(err, &se) && se.Status >= 500 {
		code := strings.ToUpper(se.Reason)
		if !errorCodeRe.MatchString(code) {
			code = strings.ToUpper(se.Code)
		}
		if !errorCodeRe.MatchString(code) {
			code = "CHANNEL_UNAVAILABLE"
		}
		server.WriteError(w, &server.Error{Code: code, Reason: se.Reason, Account: se.Account, Status: 409}, true)
		return
	}
	server.WriteError(w, err, true)
}

func (a *API) readCallOutputBytes(r *http.Request, root, callID string, requestedIdx int) ([]byte, media.Output, int, error) {
	if !callIDPattern.MatchString(callID) || requestedIdx < 0 || requestedIdx > 4 {
		return nil, media.Output{}, 0, &server.Error{Code: "INVALID_FIELD", Status: 422}
	}
	var exists int
	if err := a.Store.DB.QueryRowContext(r.Context(), "SELECT count(*) FROM calls WHERE call_id=? AND organization_id=?", callID, a.Store.Organization).Scan(&exists); err != nil {
		return nil, media.Output{}, 0, &server.Error{Code: "STORAGE_UNAVAILABLE", Status: 409}
	}
	if exists == 0 {
		return nil, media.Output{}, 0, &server.Error{Code: "CALL_NOT_FOUND", Status: 404}
	}
	var out media.Output
	var err error
	if requestedIdx == 0 {
		err = a.Store.DB.QueryRowContext(r.Context(), "SELECT idx,kind,mime,width,height,sha256,path FROM call_outputs WHERE call_id=? ORDER BY idx ASC LIMIT 1", callID).
			Scan(&out.Index, &out.Kind, &out.MIME, &out.Width, &out.Height, &out.SHA256, &out.Filename)
	} else {
		err = a.Store.DB.QueryRowContext(r.Context(), "SELECT idx,kind,mime,width,height,sha256,path FROM call_outputs WHERE call_id=? AND idx=?", callID, requestedIdx).
			Scan(&out.Index, &out.Kind, &out.MIME, &out.Width, &out.Height, &out.SHA256, &out.Filename)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, media.Output{}, 0, &server.Error{Code: "MEDIA_NOT_FOUND", Status: 404}
	}
	if err != nil {
		return nil, media.Output{}, 0, &server.Error{Code: "STORAGE_UNAVAILABLE", Status: 409}
	}
	dir, err := media.Dir(root, callID)
	if err != nil {
		return nil, media.Output{}, 0, &server.Error{Code: "INVALID_FIELD", Status: 422}
	}
	if _, err = ensureRegularInsideRoot(root, filepath.Join(dir, out.Filename)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, media.Output{}, 0, &server.Error{Code: "MEDIA_NOT_FOUND", Status: 404}
		}
		return nil, media.Output{}, 0, err
	}
	b, err := media.Read(dir, out)
	if err != nil {
		return nil, media.Output{}, 0, &server.Error{Code: "MEDIA_NOT_FOUND", Status: 404}
	}
	return b, out, out.Index, nil
}

func (a *API) readCallInputBytes(r *http.Request, root, callID string, ordinal int) ([]byte, media.Output, int, error) {
	if !callIDPattern.MatchString(callID) || ordinal < 0 || ordinal > 3 {
		return nil, media.Output{}, 0, &server.Error{Code: "INVALID_FIELD", Status: 422}
	}
	var exists int
	if err := a.Store.DB.QueryRowContext(r.Context(), "SELECT count(*) FROM calls WHERE call_id=? AND organization_id=?", callID, a.Store.Organization).Scan(&exists); err != nil {
		return nil, media.Output{}, 0, &server.Error{Code: "STORAGE_UNAVAILABLE", Status: 409}
	}
	if exists == 0 {
		return nil, media.Output{}, 0, &server.Error{Code: "CALL_NOT_FOUND", Status: 404}
	}
	var sha, name string
	err := a.Store.DB.QueryRowContext(r.Context(), "SELECT sha256,path FROM call_inputs WHERE call_id=? AND ordinal=? ORDER BY role ASC LIMIT 1", callID, ordinal).Scan(&sha, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, media.Output{}, 0, &server.Error{Code: "MEDIA_NOT_FOUND", Status: 404}
	}
	if err != nil {
		return nil, media.Output{}, 0, &server.Error{Code: "STORAGE_UNAVAILABLE", Status: 409}
	}
	if _, err = ensureRegularInsideRoot(root, filepath.Join(root, "calls", callID, "inputs", name)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, media.Output{}, 0, &server.Error{Code: "MEDIA_NOT_FOUND", Status: 404}
		}
		return nil, media.Output{}, 0, err
	}
	b, _, err := media.ReadInput(root, callID, name, sha)
	if err != nil {
		return nil, media.Output{}, 0, &server.Error{Code: "MEDIA_NOT_FOUND", Status: 404}
	}
	info, err := media.Inspect(b)
	if err != nil {
		return nil, media.Output{}, 0, &server.Error{Code: "MEDIA_CORRUPT", Status: 409}
	}
	return b, info, ordinal, nil
}

func outputsOnDisk(root, callID string, outputs []media.Output) bool {
	if root == "" || len(outputs) == 0 {
		return false
	}
	dir, err := media.Dir(root, callID)
	if err != nil {
		return false
	}
	for _, out := range outputs {
		p, err := ensureRegularInsideRoot(root, filepath.Join(dir, out.Filename))
		if err != nil {
			return false
		}
		st, err := os.Stat(p)
		if err != nil || st.Size() == 0 {
			return false
		}
	}
	return true
}

func hasAnyOutputFileOnDisk(root, callID string) bool {
	if root == "" {
		return false
	}
	dir, err := media.Dir(root, callID)
	if err != nil {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		if info, err := entry.Info(); err == nil && info.Size() > 0 {
			return true
		}
	}
	return false
}

func clearSubmissionUnknownPauseIfIdle(t *store.Tx, accountID string) error {
	var remaining int
	if err := t.Row("SELECT count(*) FROM calls WHERE account_id=? AND state='acceptance_unknown'", accountID).Scan(&remaining); err != nil {
		return err
	}
	if remaining > 0 {
		return nil
	}
	acc, err := store.FindAccount(t, accountID)
	if err != nil {
		return err
	}
	if _, ok := acc.Pause.Blocks["submission_unknown"]; !ok {
		return nil
	}
	delete(acc.Pause.Blocks, "submission_unknown")
	return store.SavePause(t, acc)
}

type cleanupRequestItem struct {
	CallID string `json:"call_id"`
	Kind   string `json:"kind"`
}

type submitInputItem struct {
	ArtifactID   string `json:"artifact_id"`
	InputID      string `json:"input_id"`
	SourceCallID string `json:"source_call_id"`
	OutputIdx    int    `json:"output_idx"`
	DataURL      string `json:"data_url"`
}

type submitParamsPayload struct {
	SelectedModel   string   `json:"-"`
	IW              *float64 `json:"iw"`
	AspectRatio     string   `json:"aspect_ratio"`
	Speed           string   `json:"speed"`
	Raw             bool     `json:"raw"`
	Thinking        bool     `json:"thinking"`
	HD              bool     `json:"hd"`
	Stealth         bool     `json:"stealth"`
	Seed            *int     `json:"seed"`
	Stylize         *int     `json:"stylize"`
	Weird           *int     `json:"weird"`
	Chaos           *int     `json:"chaos"`
	StyleReferences []struct {
		ArtifactID string `json:"artifact_id"`
		Weight     int    `json:"weight"`
	} `json:"style_references,omitempty"`
	Sref        string `json:"sref"`
	Sw          *int   `json:"sw"`
	No          string `json:"no"`
	Personalize string `json:"personalize"`
}

func (a *API) workbenchRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/calls/cleanup", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Items []cleanupRequestItem `json:"items"`
		}
		if decode(w, r, 65536, &req) != nil || len(req.Items) < 1 || len(req.Items) > 200 {
			server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
			return
		}
		seen := make(map[string]bool, len(req.Items))
		for i := range req.Items {
			id := strings.TrimSpace(req.Items[i].CallID)
			kind := strings.TrimSpace(req.Items[i].Kind)
			if id == "" || len(id) > 128 || seen[id] || (kind != "review" && kind != "failed") {
				server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
				return
			}
			req.Items[i].CallID = id
			req.Items[i].Kind = kind
			seen[id] = true
		}
		if a.imageMCPEnabled() {
			a.handleImageMCPCleanup(w, r, req.Items)
			return
		}
		root, _ := a.dataRoot()
		now := time.Now().UTC()
		recovered, removed, kept := 0, 0, 0
		err := a.Store.Write(r.Context(), func(t *store.Tx) error {
			for _, item := range req.Items {
				var createdAt string
				var galleryHidden int
				err := t.Row("SELECT created_at,gallery_hidden FROM calls WHERE call_id=? AND organization_id=?", item.CallID, a.Store.Organization).Scan(&createdAt, &galleryHidden)
				if errors.Is(err, sql.ErrNoRows) {
					kept++
					continue
				}
				if err != nil {
					return err
				}
				if galleryHidden != 0 {
					kept++
					continue
				}
				c, err := server.ReadCall(t, "call_id=? AND organization_id=?", item.CallID, a.Store.Organization)
				if err != nil {
					return err
				}
				if len(c.Outputs) > 0 {
					if c.State != "succeeded" && (c.State == "failed" || c.State == "rejected" || c.State == "cancelled" || c.State == "acceptance_unknown") && outputsOnDisk(root, c.ID, c.Outputs) {
						if _, err = t.Exec("UPDATE calls SET state='succeeded',reason_code='',gallery_hidden=0,revision=revision+1 WHERE call_id=? AND organization_id=?", c.ID, a.Store.Organization); err != nil {
							return err
						}
						if c.State == "acceptance_unknown" {
							if err = clearSubmissionUnknownPauseIfIdle(t, c.Account); err != nil {
								return err
							}
						}
						recovered++
					} else {
						kept++
					}
					continue
				}
				if hasAnyOutputFileOnDisk(root, c.ID) {
					kept++
					continue
				}
				actualKind := callCleanupKind(c.State, createdAt, galleryHidden, len(c.Outputs), now)
				if actualKind == "" || actualKind != item.Kind {
					kept++
					continue
				}
				if item.Kind == "failed" {
					if _, err = t.Exec("UPDATE calls SET gallery_hidden=1 WHERE call_id=? AND organization_id=?", c.ID, a.Store.Organization); err != nil {
						return err
					}
					removed++
					continue
				}
				if item.Kind == "review" {
					finished := store.Stamp()
					nextState, reason := "failed", "confirmed_not_accepted"
					var accepted any = false
					switch c.State {
					case "acceptance_unknown":
						nextState, reason = "failed", "confirmed_not_accepted"
						accepted = false
					case "queued":
						nextState, reason = "cancelled", "cleanup_stale"
						accepted = false
					case "submitting", "running":
						nextState, reason = "failed", "cleanup_stale"
						accepted = nil
					default:
						kept++
						continue
					}
					if _, err = t.Exec(
						"UPDATE calls SET state=?,accepted=COALESCE(?,accepted),reason_code=?,finished_at=?,gallery_hidden=1,revision=revision+1 WHERE call_id=? AND organization_id=?",
						nextState, accepted, reason, finished, c.ID, a.Store.Organization,
					); err != nil {
						return err
					}
					if _, err = t.Exec("UPDATE prompt_vault SET expires_at=? WHERE call_id=?", now.Add(24*time.Hour).Format(time.RFC3339Nano), c.ID); err != nil {
						return err
					}
					if err = store.Audit(t, c.Account, "system", "cleanup_review", map[string]string{
						"call_id":        c.ID,
						"previous_state": c.State,
						"next_state":     nextState,
						"reason_code":    reason,
					}); err != nil {
						return err
					}
					if c.State == "acceptance_unknown" {
						if err = clearSubmissionUnknownPauseIfIdle(t, c.Account); err != nil {
							return err
						}
					}
					removed++
					continue
				}
				kept++
			}
			return nil
		})
		if err != nil {
			server.WriteError(w, err, true)
			return
		}
		server.JSON(w, 200, map[string]any{
			"schema_version": 1,
			"recovered":      recovered,
			"removed":        removed,
			"kept":           kept,
		})
	})

	mux.HandleFunc("POST /v1/calls/inputs", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			DataURL   string `json:"data_url"`
			Filename  string `json:"filename"`
			ProjectID string `json:"project_id"`
		}
		if decode(w, r, 1<<20, &req) != nil || strings.TrimSpace(req.DataURL) == "" {
			server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
			return
		}
		raw, info, err := parseImageDataURL(req.DataURL)
		if err != nil {
			server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
			return
		}
		if a.imageMCPEnabled() {
			up, err := a.uploadImageMCPArtifact(r, req.ProjectID, req.Filename, raw, info)
			if err != nil {
				server.WriteError(w, err, true)
				return
			}
			server.JSON(w, 200, map[string]any{
				"schema_version": 1,
				"input_id":       up.ArtifactID,
				"artifact_id":    up.ArtifactID,
				"project_id":     up.ProjectID,
				"sha256":         up.SHA256,
				"mime":           up.MIME,
				"mime_type":      up.MIME,
				"width":          up.Width,
				"height":         up.Height,
			})
			return
		}
		root, err := a.dataRoot()
		if err != nil {
			server.WriteError(w, err, true)
			return
		}
		dir := filepath.Join(root, "staged_inputs")
		if err = os.MkdirAll(dir, 0700); err != nil {
			server.WriteError(w, &server.Error{Code: "STORAGE_UNAVAILABLE", Status: 409}, true)
			return
		}
		cleanExpiredStagedInputs(dir, time.Now())
		inputID := store.NewID("in_")
		target := filepath.Join(dir, inputID)
		if err = os.WriteFile(target+".tmp", raw, 0600); err != nil {
			server.WriteError(w, &server.Error{Code: "STORAGE_UNAVAILABLE", Status: 409}, true)
			return
		}
		if err = os.Rename(target+".tmp", target); err != nil {
			_ = os.Remove(target + ".tmp")
			server.WriteError(w, &server.Error{Code: "STORAGE_UNAVAILABLE", Status: 409}, true)
			return
		}
		server.JSON(w, 200, map[string]any{
			"schema_version": 1,
			"input_id":       inputID,
			"mime_type":      info.MIME,
			"width":          info.Width,
			"height":         info.Height,
		})
	})

	mux.HandleFunc("POST /v1/calls/media", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			CallID     string `json:"call_id"`
			ArtifactID string `json:"artifact_id"`
			Kind       string `json:"kind"`
			Idx        *int   `json:"idx"`
			Index      *int   `json:"index"`
			Thumb      bool   `json:"thumb"`
		}
		if decode(w, r, 64<<10, &req) != nil {
			server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
			return
		}
		if req.Kind == "" && strings.TrimSpace(req.ArtifactID) != "" {
			req.Kind = "output"
		}
		if req.Kind != "output" && req.Kind != "input" {
			server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
			return
		}
		if a.imageMCPEnabled() && (strings.TrimSpace(req.ArtifactID) != "" || !callIDPattern.MatchString(req.CallID)) {
			a.handleImageMCPMedia(w, r, req.CallID, req.ArtifactID, req.Kind, req.Idx, req.Index, req.Thumb)
			return
		}
		if !callIDPattern.MatchString(req.CallID) {
			server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
			return
		}
		localIdx := 0
		if req.Idx != nil {
			localIdx = *req.Idx
		} else if req.Index != nil {
			if req.Kind == "input" && *req.Index >= 1 {
				localIdx = *req.Index - 1
			} else {
				localIdx = *req.Index
			}
		}
		root, err := a.dataRoot()
		if err != nil {
			server.WriteError(w, err, true)
			return
		}
		var (
			raw         []byte
			info        media.Output
			resolvedIdx int
		)
		if req.Kind == "output" {
			raw, info, resolvedIdx, err = a.readCallOutputBytes(r, root, req.CallID, localIdx)
		} else {
			raw, info, resolvedIdx, err = a.readCallInputBytes(r, root, req.CallID, localIdx)
		}
		if err != nil {
			server.WriteError(w, err, true)
			return
		}
		encoded, outMIME, outW, outH, err := encodeMediaBytes(raw, info, req.Thumb)
		if err != nil {
			server.WriteError(w, err, true)
			return
		}
		dataURL := "data:" + outMIME + ";base64," + base64.StdEncoding.EncodeToString(encoded)
		if len(dataURL)+256 >= maxJSONMediaBytes {
			server.WriteError(w, &server.Error{Code: "MEDIA_TOO_LARGE", Status: 422}, true)
			return
		}
		server.JSON(w, 200, map[string]any{
			"schema_version": 1,
			"call_id":        req.CallID,
			"kind":           req.Kind,
			"idx":            resolvedIdx,
			"mime_type":      outMIME,
			"width":          outW,
			"height":         outH,
			"data_url":       dataURL,
		})
	})

	mux.HandleFunc("POST /v1/calls/submit", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			OperationID   string              `json:"operation_id"`
			ProjectID     string              `json:"project_id"`
			AccountID     string              `json:"account_id"`
			ModelID       string              `json:"model_id"`
			SelectedModel string              `json:"selected_model"`
			Mode          string              `json:"mode"`
			Prompt        string              `json:"prompt"`
			Params        submitParamsPayload `json:"params"`
			InputIDs      []string            `json:"input_ids"`
			Inputs        []submitInputItem   `json:"inputs"`
		}
		if decode(w, r, 1<<20, &req) != nil {
			server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
			return
		}
		if !a.imageMCPEnabled() && !a.AllowLocalSubmitFallback {
			server.WriteError(w, &server.Error{Code: "IMAGE_MCP_REQUIRED", Status: 503}, true)
			return
		}
		if !a.imageMCPEnabled() && a.Service == nil {
			server.WriteError(w, &server.Error{Code: "CHANNEL_UNAVAILABLE", Status: 409}, true)
			return
		}
		opID := strings.TrimSpace(req.OperationID)
		prompt := strings.TrimSpace(req.Prompt)
		if opID == "" || len(opID) > 128 || prompt == "" || len(prompt) > 16000 {
			server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
			return
		}
		mode := strings.TrimSpace(req.Mode)
		if mode == "" {
			mode = "generate"
		}
		if mode != "generate" && mode != "edit" {
			server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
			return
		}
		modelID := strings.TrimSpace(req.ModelID)
		if modelID == "" {
			if mode == "edit" {
				modelID = "midjourney-v8.2"
			} else {
				modelID = "midjourney-v9"
			}
		}
		if modelID != "midjourney-v9" && modelID != "midjourney-v8.2" && modelID != "midjourney-niji-8" {
			server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
			return
		}
		totalInputRefs := len(req.Inputs) + len(req.InputIDs)
		if mode == "edit" {
			if modelID == "midjourney-v9" {
				server.WriteError(w, &server.Error{Code: "CAPABILITY_NOT_SUPPORTED", Status: 422}, true)
				return
			}
			if totalInputRefs < 1 || totalInputRefs > 4 {
				server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
				return
			}
		} else if totalInputRefs > 4 {
			server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
			return
		}
		req.Params.SelectedModel = req.SelectedModel
		if req.SelectedModel != "" && req.SelectedModel != modelID && !(mode == "edit" && req.SelectedModel == "midjourney-v9" && modelID == "midjourney-v8.2") {
			server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
			return
		}
		if iw := req.Params.IW; iw != nil && (mode != "generate" || modelID != "midjourney-v9" || totalInputRefs == 0 || *iw < 0 || *iw > 3) {
			server.WriteError(w, &server.Error{Code: "INVALID_IW", Status: 422}, true)
			return
		}
		if req.Params.Thinking && modelID != "midjourney-v9" {
			server.WriteError(w, &server.Error{Code: "UNSUPPORTED_PARAMETER", Status: 422}, true)
			return
		}

		var capabilityID string
		switch {
		case modelID == "midjourney-v9" && mode == "generate":
			capabilityID = "mj.v9.generate"
		case modelID == "midjourney-v8.2" && mode == "generate":
			capabilityID = "mj.v8_2.generate"
		case modelID == "midjourney-v8.2" && mode == "edit":
			capabilityID = "mj.v8_2.edit"
		case modelID == "midjourney-niji-8" && mode == "generate":
			capabilityID = "mj.niji_8.generate"
		case modelID == "midjourney-niji-8" && mode == "edit":
			capabilityID = "mj.niji_8.edit"
		default:
			server.WriteError(w, &server.Error{Code: "CAPABILITY_NOT_SUPPORTED", Status: 422}, true)
			return
		}

		if a.imageMCPEnabled() {
			a.handleImageMCPSubmit(w, r, opID, req.ProjectID, req.AccountID, modelID, mode, prompt, capabilityID, req.Params, req.InputIDs, req.Inputs)
			return
		}
		if !a.AllowLocalSubmitFallback {
			server.WriteError(w, &server.Error{Code: "IMAGE_MCP_REQUIRED", Status: 503}, true)
			return
		}

		var resolvedInputs []server.Input
		if len(req.Inputs) > 0 {
			root, err := a.dataRoot()
			if err != nil {
				server.WriteError(w, err, true)
				return
			}
			for i, in := range req.Inputs {
				sources := 0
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
					server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
					return
				}
				var (
					imgBytes []byte
					info     media.Output
				)
				switch {
				case strings.TrimSpace(in.InputID) != "":
					id := strings.TrimSpace(in.InputID)
					if !stagedIDPattern.MatchString(id) {
						server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
						return
					}
					p, err := ensureRegularInsideRoot(root, filepath.Join(root, "staged_inputs", id))
					if err != nil {
						if errors.Is(err, os.ErrNotExist) {
							server.WriteError(w, &server.Error{Code: "INPUT_NOT_FOUND", Status: 404}, true)
							return
						}
						server.WriteError(w, err, true)
						return
					}
					imgBytes, err = os.ReadFile(p)
					if err != nil {
						server.WriteError(w, &server.Error{Code: "INPUT_NOT_FOUND", Status: 404}, true)
						return
					}
					info, err = media.Inspect(imgBytes)
					if err != nil {
						server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
						return
					}
				case strings.TrimSpace(in.SourceCallID) != "":
					outIdx := in.OutputIdx
					if outIdx == 0 {
						outIdx = 1
					}
					var err error
					imgBytes, info, _, err = a.readCallOutputBytes(r, root, strings.TrimSpace(in.SourceCallID), outIdx)
					if err != nil {
						server.WriteError(w, err, true)
						return
					}
				default:
					var err error
					imgBytes, info, err = parseImageDataURL(in.DataURL)
					if err != nil {
						server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
						return
					}
				}
				role := "image_prompt"
				if mode == "edit" && i == 0 {
					role = "source"
				}
				resolvedInputs = append(resolvedInputs, server.Input{
					Role:    role,
					Ordinal: i,
					MIME:    info.MIME,
					Bytes:   imgBytes,
				})
			}
		}

		params := map[string]any{
			"prompt": prompt,
			"mode":   mode,
		}
		if ar := strings.TrimSpace(req.Params.AspectRatio); ar != "" {
			params["ar"] = ar
		}
		if sp := strings.ToLower(strings.TrimSpace(req.Params.Speed)); sp != "" {
			params["speed"] = sp
		}
		if req.Params.Raw {
			params["raw"] = true
		}
		if req.Params.Thinking {
			params["thinking"] = true
		}
		if req.Params.IW != nil {
			params["iw"] = *req.Params.IW
		}
		if req.Params.Stylize != nil {
			params["stylize"] = *req.Params.Stylize
		}
		if req.Params.Weird != nil {
			params["weird"] = *req.Params.Weird
		}
		if req.Params.Chaos != nil {
			params["chaos"] = *req.Params.Chaos
		}
		if sref := strings.TrimSpace(req.Params.Sref); sref != "" {
			params["sref"] = sref
		}
		if req.Params.Sw != nil {
			params["sw"] = *req.Params.Sw
		}
		if no := strings.TrimSpace(req.Params.No); no != "" {
			params["no"] = no
		}
		if per := strings.TrimSpace(req.Params.Personalize); per != "" {
			params["personalize"] = per
		}

		var acctPtr *string
		if acct := strings.TrimSpace(req.AccountID); acct != "" && acct != "auto" {
			acctPtr = &acct
		}
		actor := strings.TrimSpace(r.Header.Get("X-User-Id"))
		if actor == "" {
			actor = "studio-admin"
		}
		callObj, err := a.Service.Submit(r.Context(), server.Request{
			Source:       "studio-ui",
			Organization: a.Store.Organization,
			Project:      "studio-workbench",
			User:         actor,
			Task:         "studio:" + opID,
			Key:          "ui:" + opID,
			Account:      acctPtr,
			Capability:   capabilityID,
			Model:        modelID,
			Parameters:   params,
			Inputs:       resolvedInputs,
		})
		if err != nil {
			writeStudioSubmitError(w, err)
			return
		}
		server.JSON(w, 200, map[string]any{
			"schema_version": 1,
			"call":           callObj,
		})
	})
}
