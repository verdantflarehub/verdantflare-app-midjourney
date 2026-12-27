package main

import (
	"context"
	"fmt"

	"github.com/ehmo/mj/internal/vfchannel/catalog"
	"github.com/ehmo/mj/internal/vfchannel/desktop"
	"github.com/ehmo/mj/internal/vfchannel/management"
	"github.com/ehmo/mj/internal/vfchannel/proxy"
	"github.com/ehmo/mj/internal/vfchannel/server"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func selfcheck() error {
	if os.Getenv("GOMOUFOX_SKIP_FETCH") != "1" {
		return fmt.Errorf("offline browser mode required")
	}
	python := os.Getenv("GOMOUFOX_PYTHON")
	if python == "" {
		return fmt.Errorf("python path required")
	}
	// -B and the environment suppress bytecode writes into the immutable venv.
	cmd := exec.Command(python, "-B", "-c", `import importlib.metadata as m, os, pathlib
assert m.version('camoufox') == '0.4.11'
assert m.version('playwright') == '1.57.0'
p = pathlib.Path(os.environ['GOMOUFOX_CAMOUFOX_PATH'])
assert p.is_dir() and any(x.is_file() and os.access(x, os.X_OK) for x in p.rglob('camoufox*'))
assert not os.access('/opt/camoufox', os.W_OK)
print('offline browser selfcheck passed')`)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
func run() error {
	if len(os.Args) > 1 && os.Args[1] == "selfcheck" {
		return selfcheck()
	}
	if os.Getenv("MIDJOURNEY_TOS_ACK") != "true" {
		return fmt.Errorf("MIDJOURNEY_TOS_ACK required")
	}
	max := 4
	if raw := os.Getenv("MIDJOURNEY_MAX_ACTIVE_SLOTS"); raw != "" {
		n, e := strconv.Atoi(raw)
		if e != nil {
			return fmt.Errorf("invalid active slot limit")
		}
		max = n
	}
	if max < 1 || max > 6 {
		return fmt.Errorf("invalid active slot limit")
	}
	auth := server.Auth{Internal: os.Getenv("MIDJOURNEY_INTERNAL_TOKEN"), Management: os.Getenv("MIDJOURNEY_MANAGEMENT_TOKEN"), Runtime: os.Getenv("STATION_APP_MIDJOURNEY_TOKEN"), Organization: os.Getenv("MIDJOURNEY_ORGANIZATION_ID")}
	if auth.Internal == "" || auth.Management == "" || auth.Runtime == "" || auth.Internal == auth.Management || auth.Internal == auth.Runtime || auth.Runtime == auth.Management {
		return fmt.Errorf("distinct listener credentials required")
	}
	root := os.Getenv("MIDJOURNEY_DATA_DIR")
	if root == "" {
		root = "/data/midjourney"
	}
	if e := os.MkdirAll(root, 0700); e != nil {
		return e
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	db, e := store.Open(ctx, filepath.Join(root, "channel.db"), auth.Organization)
	if e != nil {
		return e
	}
	defer db.DB.Close()
	if e = db.Recover(ctx); e != nil {
		return e
	}
	service := &server.Service{
		Store: db,
		Root:  root,
		Estimate: func(r server.Request) (string, string) {
			switch r.Parameters["speed"] {
			case "fast":
				return "", "1.5"
			case "turbo":
				return "", "3.0"
			default:
				return "", ""
			}
		},
	}
	imageMCPURL := strings.TrimSpace(os.Getenv("IMAGE_MCP_URL"))
	if imageMCPURL == "" {
		imageMCPURL = management.DefaultImageMCPURL
	}
	admin := &management.API{
		Store:         db,
		MaxSlots:      max,
		MaxAccounts:   16,
		Proxy:         proxy.Policy{Default: os.Getenv("MIDJOURNEY_DEFAULT_PROXY"), Hosts: strings.Split(os.Getenv("MIDJOURNEY_ALLOWED_PROXY_HOSTS"), ","), MinPort: 1080, MaxPort: 1099},
		ImageMCPURL:   imageMCPURL,
		ImageMCPToken: strings.TrimSpace(os.Getenv("IMAGE_MCP_BEARER_TOKEN")),
	}
	if path := os.Getenv("MIDJOURNEY_CHANNEL_FILE"); path != "" {
		cat, err := catalog.Load(path, os.Getenv("MIDJOURNEY_FIRST_VALIDATION_JSON"))
		if err != nil {
			return err
		}
		service.Admission = cat.Gate
		service.QuoteSupported = cat.SupportsQuote
		service.QuoteModels = cat.QuoteModels
		service.Catalog = cat.Document
	}
	runtime, err := newRuntime(service, max, root, "/run/midjourney", "/opt/camoufox/venv", admin.Proxy)
	if err != nil {
		return err
	}
	service.CanRefetch = func(ctx context.Context, account, job string) bool {
		w, err := runtime.worker(account)
		if err != nil {
			return false
		}
		state, err := w.Poll(ctx, job)
		return err == nil && state == "succeeded"
	}
	if e = service.RestoreOutputs(ctx); e != nil {
		return e
	}
	admin.Service = service
	admin.Worker = runtime.worker
	admin.Focus = desktop.New("/opt/midjourney/runtime/desktop-focus.sh")
	admin.Probe = func(ctx context.Context, raw string) (any, error) { return admin.Proxy.Trace(ctx, raw) }
	admin.Check = runtime.check
	admin.Refresh = runtime.refreshByID
	admin.SlotState = runtime.slots.State
	if e = runtime.discovery(ctx); e != nil {
		return e
	}
	runtime.start(ctx)
	execution := &http.Server{Addr: ":8000", Handler: service.Execution(auth), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	managementServer := &http.Server{Addr: ":8001", Handler: admin.Handler(auth), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	failures := make(chan error, 2)
	go func() { failures <- execution.ListenAndServe() }()
	go func() { failures <- managementServer.ListenAndServe() }()
	select {
	case <-ctx.Done():
	case e = <-failures:
	}
	cancel()
	service.Draining.Store(true)
	shutdown, stop := context.WithTimeout(context.Background(), 60*time.Second)
	defer stop()
	closed := make(chan error, 1)
	go func() { closed <- runtime.close(shutdown) }()
	execution.Shutdown(shutdown)
	managementServer.Shutdown(shutdown)
	if closeErr := <-closed; closeErr != nil {
		return closeErr
	}
	if e != nil && e != http.ErrServerClosed {
		return fmt.Errorf("listener failed")
	}
	return nil
}
func main() {
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
