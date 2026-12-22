// SPDX-License-Identifier: MIT

package runtimesettings

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// DefaultMaxHTTPBodyBytes is the default maximum JSON request body size (64 KiB)
// enforced by NewHTTPHandler for PUT and PATCH updates.
const DefaultMaxHTTPBodyBytes int64 = 64 << 10

type httpConfig struct {
	actorFn      func(*http.Request) string
	maxBodyBytes int64
}

// HTTPOption configures an HTTP handler created by NewHTTPHandler.
type HTTPOption func(*httpConfig)

// WithActorFunc configures a function that extracts the acting admin principal
// identifier from an inbound HTTP request for Registry.Set audit attribution.
func WithActorFunc(fn func(*http.Request) string) HTTPOption {
	return func(c *httpConfig) {
		c.actorFn = fn
	}
}

// WithMaxBodyBytes overrides the maximum JSON request body size accepted on
// PUT and PATCH requests. Non-positive values are ignored.
func WithMaxBodyBytes(n int64) HTTPOption {
	return func(c *httpConfig) {
		if n > 0 {
			c.maxBodyBytes = n
		}
	}
}

type settingsListResponse struct {
	Settings []Entry `json:"settings"`
}

type updateSettingRequest struct {
	Value *string `json:"value"`
}

type httpErrorResponse struct {
	Error string `json:"error"`
}

type decodeError struct {
	status  int
	message string
}

type httpHandler struct {
	reg          *Registry
	actorFn      func(*http.Request) string
	maxBodyBytes int64
}

// NewHTTPHandler returns a stdlib net/http handler exposing a Registry over JSON:
//
//   - GET /        -> 200 {"settings": [...]}
//   - GET /{key}   -> 200 Entry
//   - PUT /{key}   -> 200 updated Entry (JSON body {"value": "..."})
//   - PATCH /{key} -> 200 updated Entry (JSON body {"value": "..."})
//   - DELETE /{key} -> 200 default Entry
//
// Authentication and RBAC authorization are intentionally left to callers so
// this handler can be wrapped with any service-specific admin middleware.
func NewHTTPHandler(reg *Registry, opts ...HTTPOption) http.Handler {
	cfg := httpConfig{
		maxBodyBytes: DefaultMaxHTTPBodyBytes,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &httpHandler{
		reg:          reg,
		actorFn:      cfg.actorFn,
		maxBodyBytes: cfg.maxBodyBytes,
	}
}

func (h *httpHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.reg == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "runtime settings registry unavailable")
		return
	}
	if r.URL.Path == "" || r.URL.Path == "/" {
		h.handleList(w, r)
		return
	}
	key, ok := extractKeySegment(r.URL.Path)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "unknown setting key")
		return
	}
	h.handleKey(w, r, key)
}

func (h *httpHandler) handleList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, settingsListResponse{Settings: h.reg.List()})
}

func (h *httpHandler) handleKey(w http.ResponseWriter, r *http.Request, key string) {
	switch r.Method {
	case http.MethodGet:
		h.handleGet(w, key)
	case http.MethodPut, http.MethodPatch:
		h.handleSet(w, r, key)
	case http.MethodDelete:
		h.handleReset(w, r, key)
	default:
		w.Header().Set("Allow", "GET, PUT, PATCH, DELETE")
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *httpHandler) handleGet(w http.ResponseWriter, key string) {
	entry, err := h.reg.Get(key)
	if err != nil {
		writeRegistryError(w, err, "failed to load setting")
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (h *httpHandler) handleSet(w http.ResponseWriter, r *http.Request, key string) {
	val, decErr := decodeUpdateValue(w, r, h.maxBodyBytes)
	if decErr != nil {
		writeJSONError(w, decErr.status, decErr.message)
		return
	}
	actor := ""
	if h.actorFn != nil {
		actor = h.actorFn(r)
	}
	entry, err := h.reg.Set(r.Context(), key, val, actor)
	if err != nil {
		writeRegistryError(w, err, "failed to update setting")
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (h *httpHandler) handleReset(w http.ResponseWriter, r *http.Request, key string) {
	entry, err := h.reg.Reset(r.Context(), key)
	if err != nil {
		writeRegistryError(w, err, "failed to reset setting")
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func extractKeySegment(rawPath string) (string, bool) {
	key := strings.TrimPrefix(rawPath, "/")
	if key == "" || key == "." || key == ".." || strings.ContainsAny(key, "/\\") {
		return "", false
	}
	return key, true
}

func decodeUpdateValue(w http.ResponseWriter, r *http.Request, maxBytes int64) (string, *decodeError) {
	if r.Body == nil || r.Body == http.NoBody {
		return "", &decodeError{status: http.StatusBadRequest, message: "request body is required"}
	}
	limited := http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(limited)
	dec.DisallowUnknownFields()

	var req updateSettingRequest
	if err := dec.Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return "", &decodeError{status: http.StatusRequestEntityTooLarge, message: "request body too large"}
		}
		if errors.Is(err, io.EOF) {
			return "", &decodeError{status: http.StatusBadRequest, message: "request body is required"}
		}
		return "", &decodeError{status: http.StatusBadRequest, message: "invalid JSON request body"}
	}

	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return "", &decodeError{status: http.StatusRequestEntityTooLarge, message: "request body too large"}
		}
		return "", &decodeError{status: http.StatusBadRequest, message: "invalid JSON request body"}
	}

	if req.Value == nil {
		return "", &decodeError{status: http.StatusBadRequest, message: "value field is required"}
	}
	return *req.Value, nil
}

func writeRegistryError(w http.ResponseWriter, err error, internalMsg string) {
	switch {
	case errors.Is(err, ErrUnknownKey):
		writeJSONError(w, http.StatusNotFound, "unknown setting key")
	case errors.Is(err, ErrInvalidValue):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrReadOnlySource):
		w.Header().Set("Allow", http.MethodGet)
		writeJSONError(w, http.StatusMethodNotAllowed, "runtime settings registry is read-only")
	default:
		writeJSONError(w, http.StatusInternalServerError, internalMsg)
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	body, _ := json.Marshal(payload)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, httpErrorResponse{Error: message})
}
