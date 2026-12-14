package webserver

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"app-sandbox/assets"
	"app-sandbox/internal/docker"
	"app-sandbox/internal/imageprofile"
)

type imageListItem struct {
	Name  string `json:"name"`
	Built bool   `json:"built"`
	Tag   string `json:"tag"`
}

type imageDetail struct {
	Name       string `json:"name"`
	Dockerfile string `json:"dockerfile"`
	Tag        string `json:"tag"`
	Built      bool   `json:"built"`
}

type putImageBody struct {
	Dockerfile string `json:"dockerfile"`
}

type buildImageBody struct {
	Force bool `json:"force"`
}

func registerImages(e *gin.Engine, deps Deps) {
	if deps.ImageStore == nil {
		return
	}

	e.GET("/api/images", func(c *gin.Context) {
		names, err := deps.ImageStore.List()
		if err != nil {
			abortJSON(c, http.StatusInternalServerError, "image_store_failed", err.Error())
			return
		}
		items := make([]imageListItem, 0, len(names))
		for _, name := range names {
			prof, err := deps.ImageStore.Load(name)
			if err != nil {
				// Best-effort: skip entries that disappeared/became unreadable.
				continue
			}
			tag := docker.ProfileImageTag(prof.Name, prof.Dockerfile, "none")
			if deps.Adapter == nil {
				items = append(items, imageListItem{Name: name, Built: false, Tag: ""})
				continue
			}
			exists, err := deps.Adapter.ImageExists(tag)
			if err != nil {
				// Docker unavailable/check failed: degrade.
				items = append(items, imageListItem{Name: name, Built: false, Tag: ""})
				continue
			}
			items = append(items, imageListItem{Name: name, Built: exists, Tag: tag})
		}
		c.JSON(http.StatusOK, items)
	})

	e.GET("/api/images/default-dockerfile", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"dockerfile": assets.Dockerfile})
	})

	e.GET("/api/images/:name", func(c *gin.Context) {
		name := c.Param("name")
		if err := imageprofile.ValidateName(name); err != nil {
			abortJSON(c, http.StatusBadRequest, "invalid_image_name", err.Error())
			return
		}
		prof, err := deps.ImageStore.Load(name)
		if err != nil {
			if isImageNotFound(err) {
				abortJSON(c, http.StatusNotFound, "image_not_found", "image profile not found: "+name)
				return
			}
			abortJSON(c, http.StatusInternalServerError, "image_store_failed", err.Error())
			return
		}
		tag := docker.ProfileImageTag(prof.Name, prof.Dockerfile, "none")
		built := false
		if deps.Adapter != nil {
			exists, err := deps.Adapter.ImageExists(tag)
			if err == nil {
				built = exists
			} else {
				// Docker unavailable/check failed: degrade.
				tag = ""
			}
		}
		c.JSON(http.StatusOK, imageDetail{Name: prof.Name, Dockerfile: prof.Dockerfile, Tag: tag, Built: built})
	})

	e.PUT("/api/images/:name", func(c *gin.Context) {
		name := c.Param("name")
		if err := imageprofile.ValidateName(name); err != nil {
			abortJSON(c, http.StatusBadRequest, "invalid_image_name", err.Error())
			return
		}
		var body putImageBody
		if err := c.ShouldBindJSON(&body); err != nil {
			abortJSON(c, http.StatusBadRequest, "invalid_body", "malformed image body")
			return
		}
		if strings.TrimSpace(body.Dockerfile) == "" {
			abortJSON(c, http.StatusBadRequest, "invalid_body", "dockerfile must not be empty")
			return
		}
		if err := deps.ImageStore.Save(&imageprofile.Profile{Name: name, Dockerfile: body.Dockerfile}); err != nil {
			abortJSON(c, http.StatusInternalServerError, "image_store_failed", err.Error())
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	e.DELETE("/api/images/:name", func(c *gin.Context) {
		name := c.Param("name")
		if err := imageprofile.ValidateName(name); err != nil {
			abortJSON(c, http.StatusBadRequest, "invalid_image_name", err.Error())
			return
		}
		if err := deps.ImageStore.Remove(name); err != nil {
			if isImageNotFound(err) {
				abortJSON(c, http.StatusNotFound, "image_not_found", "image profile not found: "+name)
				return
			}
			abortJSON(c, http.StatusInternalServerError, "image_store_failed", err.Error())
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	e.POST("/api/images/:name/build", func(c *gin.Context) {
		name := c.Param("name")
		if err := imageprofile.ValidateName(name); err != nil {
			abortJSON(c, http.StatusBadRequest, "invalid_image_name", err.Error())
			return
		}
		var body buildImageBody
		// Body is optional; ignore bind errors when empty.
		if c.Request.Body != nil {
			_ = c.ShouldBindJSON(&body)
		}
		if deps.Adapter == nil {
			abortJSON(c, http.StatusInternalServerError, "docker_unavailable", "docker adapter not configured")
			return
		}
		tag, output, err := docker.EnsureProfileImage(deps.Adapter, deps.ImageStore, deps.Paths.CacheDir(), name, "none", body.Force, nil)
		if err != nil {
			if isImageNotFound(err) {
				abortJSON(c, http.StatusNotFound, "image_not_found", "image profile not found: "+name)
				return
			}
			if isImageContractError(err) {
				abortJSON(c, http.StatusBadRequest, "image_contract_error", err.Error())
				return
			}
			msg := err.Error()
			if strings.TrimSpace(output) != "" {
				msg = msg + "\n" + output
			}
			abortJSON(c, http.StatusBadGateway, "image_build_failed", msg)
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true, "tag": tag, "output": output})
	})
}

func isImageNotFound(err error) bool {
	return strings.Contains(err.Error(), "image profile not found")
}

func isImageContractError(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "dockerfile contract:") || strings.Contains(msg, "entrypoint does not invoke sandbox-entrypoint.sh")
}
