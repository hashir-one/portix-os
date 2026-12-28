package handlers

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/filemanager"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
)

// FileManagerHandler handles file management endpoints
type FileManagerHandler struct{}

// NewFileManagerHandler creates a new handler
func NewFileManagerHandler() *FileManagerHandler {
	return &FileManagerHandler{}
}

// Browse handles GET /api/files/browse?path=/some/dir
func (h *FileManagerHandler) Browse(c *gin.Context) {
	defPath := "/"
	if config.Get().Mode == config.ModeAndroid {
		defPath = config.Get().DataDir
	}
	path := c.DefaultQuery("path", defPath)
	result, err := filemanager.Browse(path)
	if err != nil {
		httputil.Error(c, 400, err.Error())
		return
	}
	httputil.Success(c, result)
}

// ReadFile handles GET /api/files/read?path=/some/file
func (h *FileManagerHandler) ReadFile(c *gin.Context) {
	path := c.Query("path")
	if path == "" {
		httputil.Error(c, 400, "path is required")
		return
	}

	content, err := filemanager.ReadFile(path)
	if err != nil {
		httputil.Error(c, 400, err.Error())
		return
	}
	httputil.Success(c, content)
}

// WriteFile handles POST /api/files/write
func (h *FileManagerHandler) WriteFile(c *gin.Context) {
	var req struct {
		Path    string `json:"path" binding:"required"`
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, 400, "path is required")
		return
	}

	if err := filemanager.WriteFile(req.Path, req.Content); err != nil {
		httputil.Error(c, 500, err.Error())
		return
	}
	httputil.Success(c, gin.H{"message": "file saved", "path": req.Path})
}

// CreateFile handles POST /api/files/create
func (h *FileManagerHandler) CreateFile(c *gin.Context) {
	var req struct {
		Path  string `json:"path" binding:"required"`
		IsDir bool   `json:"is_dir"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, 400, "path is required")
		return
	}

	var err error
	if req.IsDir {
		err = filemanager.CreateDirectory(req.Path)
	} else {
		err = filemanager.CreateFile(req.Path)
	}
	if err != nil {
		httputil.Error(c, 500, err.Error())
		return
	}
	httputil.Created(c, gin.H{"message": "created", "path": req.Path})
}

// Rename handles POST /api/files/rename
func (h *FileManagerHandler) Rename(c *gin.Context) {
	var req struct {
		Path    string `json:"path" binding:"required"`
		NewName string `json:"new_name" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, 400, "path and new_name are required")
		return
	}

	if err := filemanager.Rename(req.Path, req.NewName); err != nil {
		httputil.Error(c, 500, err.Error())
		return
	}
	httputil.Success(c, gin.H{"message": "renamed"})
}

// Move handles POST /api/files/move
func (h *FileManagerHandler) Move(c *gin.Context) {
	var req struct {
		Source string `json:"source" binding:"required"`
		Dest   string `json:"dest" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, 400, "source and dest are required")
		return
	}

	if err := filemanager.Move(req.Source, req.Dest); err != nil {
		httputil.Error(c, 500, err.Error())
		return
	}
	httputil.Success(c, gin.H{"message": "moved"})
}

// CopyFiles handles POST /api/files/copy
func (h *FileManagerHandler) CopyFiles(c *gin.Context) {
	var req struct {
		Source string `json:"source" binding:"required"`
		Dest   string `json:"dest" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, 400, "source and dest are required")
		return
	}

	if err := filemanager.Copy(req.Source, req.Dest); err != nil {
		httputil.Error(c, 500, err.Error())
		return
	}
	httputil.Success(c, gin.H{"message": "copied"})
}

// Delete handles POST /api/files/delete
func (h *FileManagerHandler) Delete(c *gin.Context) {
	var req struct {
		Path string `json:"path" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, 400, "path is required")
		return
	}

	if err := filemanager.Delete(req.Path); err != nil {
		httputil.Error(c, 500, err.Error())
		return
	}
	httputil.Success(c, gin.H{"message": "deleted"})
}

// Chmod handles POST /api/files/chmod
func (h *FileManagerHandler) Chmod(c *gin.Context) {
	var req struct {
		Path string `json:"path" binding:"required"`
		Mode string `json:"mode" binding:"required"` // e.g. "0755"
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, 400, "path and mode are required")
		return
	}

	modeVal, err := strconv.ParseUint(req.Mode, 8, 32)
	if err != nil {
		httputil.Error(c, 400, "invalid mode: "+req.Mode)
		return
	}

	if err := filemanager.ChangePermissions(req.Path, os.FileMode(modeVal)); err != nil {
		httputil.Error(c, 500, err.Error())
		return
	}
	httputil.Success(c, gin.H{"message": "permissions changed"})
}

// Search handles GET /api/files/search?path=/&query=filename
func (h *FileManagerHandler) Search(c *gin.Context) {
	defRoot := "/"
	if config.Get().Mode == config.ModeAndroid {
		defRoot = config.Get().DataDir
	}
	root := c.DefaultQuery("path", defRoot)
	query := c.Query("query")
	if query == "" {
		httputil.Error(c, 400, "query is required")
		return
	}

	results, err := filemanager.Search(root, query, 50)
	if err != nil {
		httputil.Error(c, 500, err.Error())
		return
	}
	httputil.Success(c, results)
}

// Upload handles POST /api/files/upload (streaming multipart form, low RAM)
func (h *FileManagerHandler) Upload(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, filemanager.MaxUploadSize+2*1024*1024)

	mr, err := c.Request.MultipartReader()
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			httputil.Error(c, http.StatusRequestEntityTooLarge, "file exceeds max upload size (100 MB)")
			return
		}
		httputil.Error(c, http.StatusBadRequest, "invalid multipart upload: "+err.Error())
		return
	}

	destDir := ""
	savedPath := ""
	filename := ""
	var size int64

	defaultTmp := "/tmp"
	if config.Get().Mode == config.ModeAndroid {
		defaultTmp = filepath.Join(config.Get().DataDir, "tmp")
		_ = os.MkdirAll(defaultTmp, 0700)
	}

	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) || strings.Contains(err.Error(), "request body too large") {
				if savedPath != "" {
					_ = os.Remove(savedPath)
				}
				httputil.Error(c, http.StatusRequestEntityTooLarge, "file exceeds max upload size (100 MB)")
				return
			}
			if savedPath != "" {
				_ = os.Remove(savedPath)
			}
			httputil.Error(c, http.StatusBadRequest, "upload interrupted: "+err.Error())
			return
		}

		if part.FormName() == "path" {
			buf := make([]byte, 4096)
			n, _ := io.ReadFull(part, buf)
			destDir = strings.TrimSpace(string(buf[:n]))
			_ = part.Close()
			continue
		}

		if part.FormName() == "file" {
			target := destDir
			if target == "" {
				target = defaultTmp
			}
			filename = part.FileName()
			p, saveErr := filemanager.SaveUpload(target, filename, part)
			_ = part.Close()
			if saveErr != nil {
				if strings.Contains(saveErr.Error(), "max upload size") || strings.Contains(saveErr.Error(), "request body too large") {
					httputil.Error(c, http.StatusRequestEntityTooLarge, "file exceeds max upload size (100 MB)")
					return
				}
				httputil.Error(c, http.StatusInternalServerError, saveErr.Error())
				return
			}
			savedPath = p
			if st, statErr := os.Stat(p); statErr == nil {
				size = st.Size()
			}
			continue
		}
		_ = part.Close()
	}

	if savedPath == "" {
		httputil.Error(c, http.StatusBadRequest, "no file provided")
		return
	}

	// If a client sent 'file' before 'path', move from defaultTmp into destDir safely
	if destDir != "" && filepath.Dir(savedPath) == filepath.Clean(defaultTmp) && filepath.Clean(destDir) != filepath.Clean(defaultTmp) {
		f, openErr := os.Open(savedPath)
		if openErr != nil {
			httputil.Error(c, http.StatusInternalServerError, openErr.Error())
			return
		}
		movedPath, moveErr := filemanager.SaveUpload(destDir, filename, f)
		f.Close()
		_ = os.Remove(savedPath)
		if moveErr != nil {
			httputil.Error(c, http.StatusInternalServerError, moveErr.Error())
			return
		}
		savedPath = movedPath
	}

	httputil.Success(c, gin.H{
		"message":  "uploaded",
		"path":     savedPath,
		"filename": filepath.Base(filename),
		"size":     size,
	})
}

// sanitizeFilename removes characters that could cause header injection
func sanitizeFilename(name string) string {
	name = strings.Map(func(r rune) rune {
		if r == '"' || r == '\\' || r == '\n' || r == '\r' {
			return '_'
		}
		return r
	}, name)
	return name
}

// Download handles GET /api/files/download?path=/some/file
func (h *FileManagerHandler) Download(c *gin.Context) {
	path := c.Query("path")
	if path == "" {
		httputil.Error(c, 400, "path is required")
		return
	}

	name, size, err := filemanager.GetDownloadInfo(path)
	if err != nil {
		httputil.Error(c, 404, err.Error())
		return
	}

	safeName := sanitizeFilename(name)

	// Use size == 0 as a hint it might be a directory, but also check IsDir
	info, _ := os.Stat(path)
	if info != nil && info.IsDir() {
		// Zip download for directories
		c.Header("Content-Type", "application/zip")
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.zip"`, safeName))
		filemanager.ZipDownload(path, c.Writer)
		return
	}

	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, safeName))
	c.Header("Content-Length", fmt.Sprintf("%d", size))
	c.File(path)
}

// Zip handles POST /api/files/zip
func (h *FileManagerHandler) Zip(c *gin.Context) {
	var req struct {
		Paths []string `json:"paths"`
		Dest  string   `json:"dest"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Paths) == 0 || strings.TrimSpace(req.Dest) == "" {
		httputil.Error(c, http.StatusBadRequest, "paths and dest are required")
		return
	}
	outPath, size, err := filemanager.CreateZip(req.Paths, strings.TrimSpace(req.Dest))
	if err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	httputil.Success(c, gin.H{"path": outPath, "size": size, "message": "Archive created"})
}

// Unzip handles POST /api/files/unzip
func (h *FileManagerHandler) Unzip(c *gin.Context) {
	var req struct {
		Path string `json:"path"`
		Dest string `json:"dest"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Path) == "" {
		httputil.Error(c, http.StatusBadRequest, "path is required")
		return
	}
	files, total, err := filemanager.ExtractZip(strings.TrimSpace(req.Path), strings.TrimSpace(req.Dest))
	if err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	httputil.Success(c, gin.H{"files": files, "bytes": total, "message": fmt.Sprintf("Extracted %d files", files)})
}
