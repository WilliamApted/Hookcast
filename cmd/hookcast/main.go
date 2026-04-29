package main

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"hookcast/internal/auth"
	"hookcast/internal/config"
	"hookcast/internal/handler"
	"hookcast/internal/store"
	"hookcast/web"
)

func main() {
	dataDir := envOr("DATA_DIR", "./data")
	addr := envOr("ADDR", ":8080")
	bufSize := envInt("BUFFER_SIZE", 25)
	secureCookie := envBool("SECURE_COOKIE", false)
	publicBase := envOr("PUBLIC_BASE_URL", "")
	failedMaxMB := int64(envInt("FAILED_MAX_MB", 50))
	replayMinSecs := envInt("REPLAY_MIN_INTERVAL", 5)

	cfg, err := config.Load(dataDir, replayMinSecs, failedMaxMB)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	// Config.json is the source of truth for runtime-tunable settings after first boot.
	failedMaxMB = cfg.FailedMaxMB
	replayMinInterval := time.Duration(cfg.ReplayMinInterval) * time.Second

	keyBytes, err := cfg.SessionKeyBytes()
	if err != nil {
		log.Fatalf("decode session key: %v", err)
	}
	authMgr := auth.New(keyBytes, cfg.AdminUsername, secureCookie)

	st, err := store.Open(dataDir, bufSize, failedMaxMB)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}

	staticSub, err := fs.Sub(web.StaticFS, "static")
	if err != nil {
		log.Fatalf("static fs: %v", err)
	}

	app, err := handler.New(st, authMgr, cfg, web.TemplatesFS, staticSub)
	if err != nil {
		log.Fatalf("init handlers: %v", err)
	}
	app.PublicBaseURL = publicBase
	app.ReplayInterval = replayMinInterval
	app.Addr = addr
	app.DataDir = dataDir
	app.BufferSize = bufSize

	mux := http.NewServeMux()

	// Public routes (no auth).
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(staticSub))))
	mux.HandleFunc("POST /hook/{token}", app.ReceiveHook)
	mux.HandleFunc("GET /healthz", app.Healthz)
	mux.HandleFunc("GET /login", app.LoginGet)
	mux.HandleFunc("POST /login", app.LoginPost(cfg))
	mux.HandleFunc("/logout", app.Logout)

	// Authenticated routes live on a sub-mux so we can wrap a single middleware.
	authed := http.NewServeMux()

	authed.HandleFunc("/", app.Root)

	authed.HandleFunc("GET /graph", app.GraphView)
	authed.HandleFunc("GET /graph/data", app.GraphData)

	authed.HandleFunc("GET /settings", app.SettingsGet)
	authed.HandleFunc("POST /settings", app.SettingsPost)

	authed.HandleFunc("GET /projects", app.ProjectsList)
	authed.HandleFunc("POST /projects", app.ProjectsCreate)
	authed.HandleFunc("POST /projects/{pid}/rename", app.ProjectsRename)
	authed.HandleFunc("POST /projects/{pid}/duplicate", app.ProjectsDuplicate)
	authed.HandleFunc("POST /projects/{pid}/delete", app.ProjectsDelete)

	authed.HandleFunc("GET /projects/{pid}/sources", app.SourcesList)
	authed.HandleFunc("GET /projects/{pid}/sources/partial", app.SourcesPartial)
	authed.HandleFunc("POST /projects/{pid}/sources", app.SourcesCreate)

	authed.HandleFunc("GET /projects/{pid}/sources/{sid}", app.SourceDetail)
	authed.HandleFunc("GET /projects/{pid}/sources/{sid}/edit", app.SourceEditForm)
	authed.HandleFunc("POST /projects/{pid}/sources/{sid}/update", app.SourceUpdate)
	authed.HandleFunc("POST /projects/{pid}/sources/{sid}/rotate", app.SourceRotateToken)
	authed.HandleFunc("POST /projects/{pid}/sources/{sid}/delete", app.SourceDelete)
	authed.HandleFunc("POST /projects/{pid}/sources/{sid}/reset", app.SourceReset)

	authed.HandleFunc("GET /projects/{pid}/sources/{sid}/buffer", app.Buffer)
	authed.HandleFunc("GET /projects/{pid}/sources/{sid}/buffer/partial", app.BufferPartial)

	authed.HandleFunc("POST /projects/{pid}/sources/{sid}/test", app.SourceTestSend)

	authed.HandleFunc("POST /projects/{pid}/sources/{sid}/failures/{fid}/replay", app.FailureReplay)
	authed.HandleFunc("POST /projects/{pid}/sources/{sid}/failures/{fid}/dismiss", app.FailureDismiss)
	authed.HandleFunc("POST /projects/{pid}/sources/{sid}/failures/replay-all", app.FailureReplayAll)
	authed.HandleFunc("POST /projects/{pid}/sources/{sid}/failures/dismiss-all", app.FailureDismissAll)

	authed.HandleFunc("POST /projects/{pid}/sources/{sid}/rules", app.RulesCreate)
	authed.HandleFunc("GET /projects/{pid}/sources/{sid}/rules/{rid}/edit", app.RulesEditForm)
	authed.HandleFunc("POST /projects/{pid}/sources/{sid}/rules/{rid}/update", app.RulesUpdate)
	authed.HandleFunc("POST /projects/{pid}/sources/{sid}/rules/{rid}/delete", app.RulesDelete)

	mux.Handle("/", authMgr.RequireAuth(authed))

	srv := &http.Server{
		Addr:              addr,
		Handler:           withLogging(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}

	stop := make(chan struct{})
	go st.StartFlushLoop(stop, 10*time.Second)

	go func() {
		log.Printf("Hookcast listening on %s · data %s · buffer %d", addr, dataDir, bufSize)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen: %v", err)
		}
	}()

	sigCtx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	<-sigCtx.Done()

	log.Println("shutting down...")
	close(stop)

	shutdownCtx, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel2()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("server shutdown: %v", err)
	}
	if err := st.Flush(); err != nil {
		log.Printf("final stats flush: %v", err)
	}
	log.Println("bye.")
}

func withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start))
	})
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		switch v {
		case "1", "true", "TRUE", "yes":
			return true
		case "0", "false", "FALSE", "no":
			return false
		}
	}
	return def
}
