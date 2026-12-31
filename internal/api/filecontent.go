package api

import (
	"context"
	"errors"
	"net/http"

	"livemirror/internal/queue"
	"livemirror/internal/store"
)

type fileContentInput struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	// BaseSHA256 names the version that was edited, as the GET returned it.
	BaseSHA256 string `json:"base_sha256"`
}

// getFileContent returns a stored text file for the editor.
func (s *Server) getFileContent(w http.ResponseWriter, r *http.Request) {
	f, err := s.Queue.ReadText(r.Context(), r.PathValue("id"), r.URL.Query().Get("path"))
	s.writeFileContent(w, f, err)
}

// setFileContent stores an edited text file and locks it.
func (s *Server) setFileContent(w http.ResponseWriter, r *http.Request) {
	var in fileContentInput
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	// The file and its record change together, even if the browser goes away.
	f, err := s.Queue.SaveText(context.WithoutCancel(r.Context()), r.PathValue("id"), in.Path, in.Content, in.BaseSHA256)
	s.writeFileContent(w, f, err)
}

func (s *Server) writeFileContent(w http.ResponseWriter, f *queue.TextFile, err error) {
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, f)
	case errors.Is(err, queue.ErrUnknownMirror), errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, err)
	case errors.Is(err, queue.ErrBusy), errors.Is(err, queue.ErrFileChanged):
		writeErr(w, http.StatusConflict, err)
	case errors.Is(err, queue.ErrTooLarge):
		writeErr(w, http.StatusRequestEntityTooLarge, err)
	case errors.Is(err, queue.ErrNotText):
		writeErr(w, http.StatusUnsupportedMediaType, err)
	default:
		writeErr(w, http.StatusBadRequest, err)
	}
}
