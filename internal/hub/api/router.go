package api

import (
	"errors"
	"io/fs"
	"net/http"

	"deviceavg/internal/config"
	"deviceavg/internal/hub/api/middleware"
	"deviceavg/internal/model"
	"deviceavg/internal/store"
	"deviceavg/internal/transport"
	"deviceavg/internal/updateclient"

	"github.com/gin-gonic/gin"
)

type handlers struct {
	store   *store.Store
	updater *updateclient.Client
}

func NewRouter(cfg config.Hub, database *store.Store, updater *updateclient.Client, web fs.FS) (*gin.Engine, error) {
	if !model.ValidHash(cfg.AdminToken) {
		return nil, errors.New("a valid admin_token is required for Hub routes")
	}
	engine := gin.New()
	engine.RedirectTrailingSlash = false
	engine.HandleMethodNotAllowed = true
	if err := engine.SetTrustedProxies(nil); err != nil {
		return nil, err
	}
	engine.Use(middleware.SecurityHeaders, middleware.Recovery(), middleware.RequireLocalHTTP)
	engine.NoRoute(func(c *gin.Context) {
		http.NotFound(c.Writer, c.Request)
	})
	engine.NoMethod(func(c *gin.Context) {
		http.Error(c.Writer, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	})

	files := http.FileServerFS(web)
	for _, path := range []string{"/", "/app.js", "/style.css"} {
		getAndHead(engine, path, func(c *gin.Context) {
			c.Header("Cache-Control", "no-cache")
			files.ServeHTTP(c.Writer, c.Request)
		})
	}
	getAndHead(engine, "/healthz", func(c *gin.Context) {
		transport.Write(c.Writer, http.StatusOK, map[string]string{"status": "ok", "version": model.Version})
	})

	auth := adminAuth{token: cfg.AdminToken, secureCookie: cfg.SecureCookie}
	h := handlers{store: database, updater: updater}
	engine.Any("/mcp", gin.WrapH(h.mcpHandler(auth)))
	v1 := engine.Group("/api/v1")
	v1.POST("/login", middleware.RequireBrowserRequest, auth.login)

	runner := v1.Group("/runner")
	runner.POST("/enroll", h.enroll)
	runner.POST("/sync", h.sync)

	admin := v1.Group("", middleware.RequireAdmin(sessionCookie, auth.validAdmin, auth.validSession))
	getAndHead(admin, "/session", session)
	admin.POST("/logout", auth.logout)

	enrollments := admin.Group("/enrollments")
	enrollments.POST("", h.ticket)
	enrollments.POST("/install", h.runnerInstall)

	runners := admin.Group("/runners")
	getAndHead(runners, "", h.runners)
	getAndHead(runners, "/:id/metrics", h.history)
	runners.POST("/:id/update", h.applyRunner)
	runners.POST("/:id/tools/:tool", h.runTool)

	jobs := admin.Group("/jobs")
	getAndHead(jobs, "", h.jobs)
	jobs.POST("", h.addJob)
	getAndHead(jobs, "/:id", h.job)

	updates := admin.Group("/updates")
	getAndHead(updates, "/hub", h.hubUpdate)
	updates.POST("/hub", h.applyHub)
	return engine, nil
}

func getAndHead(routes gin.IRoutes, path string, handler gin.HandlerFunc) {
	routes.GET(path, handler)
	routes.HEAD(path, handler)
}
