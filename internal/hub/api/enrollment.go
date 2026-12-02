package api

import (
	"fmt"
	"net/http"
	"strings"

	"deviceavg/internal/model"
	"deviceavg/internal/release"
	"deviceavg/internal/store"
	"deviceavg/internal/transport"

	"github.com/gin-gonic/gin"
)

func (h handlers) ticket(c *gin.Context) {
	value, err := h.store.NewTicket(c.Request.Context())
	respond(c, http.StatusCreated, value, err)
}

func (h handlers) runnerInstall(c *gin.Context) {
	var request struct {
		HubURL string `json:"hub_url"`
	}
	if !readJSON(c, &request, 2048) {
		return
	}
	hubURL, err := transport.HubURL(strings.TrimSpace(request.HubURL))
	if err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if !release.ValidRepo(release.Repository) {
		fail(c, http.StatusInternalServerError, "invalid GitHub release repository")
		return
	}
	ticket, err := h.store.NewTicket(c.Request.Context())
	if err != nil {
		respond(c, http.StatusCreated, nil, err)
		return
	}
	transport.Write(c.Writer, http.StatusCreated, struct {
		store.Ticket
		Commands map[string]string `json:"commands"`
	}{
		Ticket: ticket, Commands: runnerInstallCommands(hubURL, release.Repository, ticket.Token),
	})
}

const runnerLinux = `curl -fsSL %s | sudo bash -s -- runner --hub-url %s --enrollment-token %s`

const runnerWindows = `& { $ticketFile = [IO.Path]::GetTempFileName(); try { [IO.File]::WriteAllText($ticketFile, %s, [Text.Encoding]::ASCII); & ([scriptblock]::Create([Text.Encoding]::UTF8.GetString((Invoke-WebRequest -UseBasicParsing -Uri %s -ErrorAction Stop).RawContentStream.ToArray()))) -Role runner -HubUrl %s -EnrollmentTokenFile $ticketFile } finally { Remove-Item -LiteralPath $ticketFile -ErrorAction SilentlyContinue } }`

func runnerInstallCommands(hubURL, repo, token string) map[string]string {
	tag := ""
	if !release.ValidTag(model.Version) {
		tag = release.MainTag
	}
	releases := release.DownloadBase(repo, tag)
	bashQuote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	powerShellQuote := func(s string) string {
		return "'" + strings.NewReplacer("'", "''", "‘", "‘‘", "’", "’’", "‚", "‚‚", "‛", "‛‛").Replace(s) + "'"
	}
	return map[string]string{
		"linux":   fmt.Sprintf(runnerLinux, bashQuote(releases+"install.sh"), bashQuote(hubURL), bashQuote(token)),
		"windows": fmt.Sprintf(runnerWindows, powerShellQuote(token), powerShellQuote(releases+"install.ps1"), powerShellQuote(hubURL)),
	}
}
