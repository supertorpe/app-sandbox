package webserver

import (
	"errors"
	"io/fs"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"app-sandbox/internal/config"
)

// configListItem is one entry of GET /api/configs.
type configListItem struct {
	Name string `json:"name"`
}

// registerConfigs wires the named-config CRUD API. Handlers are thin
// wrappers over config.Store: they map store errors onto the error
// envelope and apply env-value redaction on read — no business logic here
// (full RunSpec validation stays at launch/preview, Task 14).
func registerConfigs(e *gin.Engine, deps Deps) {
	e.GET("/api/configs", func(c *gin.Context) {
		names, err := deps.Store.List()
		if err != nil {
			abortJSON(c, http.StatusInternalServerError, "config_store_failed", err.Error())
			return
		}
		// make() keeps the body a JSON array even when empty ([] not null).
		items := make([]configListItem, len(names))
		for i, n := range names {
			items[i] = configListItem{Name: n}
		}
		c.JSON(http.StatusOK, items)
	})

	e.GET("/api/configs/:name", func(c *gin.Context) {
		name := c.Param("name")
		if err := config.ValidateName(name); err != nil {
			abortJSON(c, http.StatusBadRequest, "invalid_config_name", err.Error())
			return
		}
		cfg, err := deps.Store.Load(name)
		if err != nil {
			if isConfigNotFound(err) {
				abortJSON(c, http.StatusNotFound, "config_not_found", "config not found: "+name)
				return
			}
			abortJSON(c, http.StatusInternalServerError, "config_store_failed", err.Error())
			return
		}
		// Redaction applies to the JSON read; reveal=1 is the sole
		// exception and is never logged (handlers log nothing at all).
		if c.Query("reveal") != "1" {
			redactConfig(cfg)
		}
		c.JSON(http.StatusOK, cfg)
	})

	e.PUT("/api/configs/:name", func(c *gin.Context) {
		name := c.Param("name")
		if err := config.ValidateName(name); err != nil {
			abortJSON(c, http.StatusBadRequest, "invalid_config_name", err.Error())
			return
		}
		var cfg config.NamedConfig
		if err := c.ShouldBindJSON(&cfg); err != nil {
			abortJSON(c, http.StatusBadRequest, "invalid_body", "malformed config body")
			return
		}
		// Name-only validation (parity with Rust Store::save): the path
		// names the resource, so a stale body Name is ignored; Store.Save
		// re-checks the name and writes 0600. RunSpec validity is not
		// checked here — Save As must work for configs whose app file has
		// moved.
		cfg.Name = name
		if err := deps.Store.Save(&cfg); err != nil {
			abortJSON(c, http.StatusInternalServerError, "config_store_failed", err.Error())
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	e.DELETE("/api/configs/:name", func(c *gin.Context) {
		name := c.Param("name")
		if err := config.ValidateName(name); err != nil {
			abortJSON(c, http.StatusBadRequest, "invalid_config_name", err.Error())
			return
		}
		if err := deps.Store.Remove(name); err != nil {
			if isConfigNotFound(err) {
				abortJSON(c, http.StatusNotFound, "config_not_found", "config not found: "+name)
				return
			}
			abortJSON(c, http.StatusInternalServerError, "config_store_failed", err.Error())
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
}

// redactConfig masks every env value in place — the same rule as
// Store.Show, applied to the JSON representation (Show returns TOML text,
// which this API does not use). Load returns a fresh parse, so the stored
// file is untouched.
func redactConfig(cfg *config.NamedConfig) {
	for k := range cfg.Env.Vars {
		cfg.Env.Vars[k] = "<redacted>"
	}
	for i, ev := range cfg.Options.EnvVars {
		if k, _, found := strings.Cut(ev, "="); found {
			cfg.Options.EnvVars[i] = k + "=<redacted>"
		} else {
			cfg.Options.EnvVars[i] = "<redacted>"
		}
	}
}

// isConfigNotFound classifies store errors meaning "no such config": Load
// wraps the ENOENT from os.ReadFile; Remove reports its own message.
func isConfigNotFound(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || strings.HasPrefix(err.Error(), "config not found")
}
