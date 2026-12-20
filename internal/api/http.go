package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/scoifa/compute/internal/store"
	"github.com/scoifa/compute/internal/work"
)

const MaxResponse = 2 << 20

type Handler struct {
	db    *store.Store
	admin [32]byte
	slots chan struct{}
	log   *slog.Logger
}

func Serve(db *store.Store, token string, logger *slog.Logger) http.Handler {
	h := &Handler{db: db, admin: sha256.Sum256([]byte(token)), slots: make(chan struct{}, 24), log: logger}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if _, err := h.db.Metrics(r.Context()); err != nil {
			problem(w, 503, "database unavailable")
			return
		}
		write(w, 200, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /v1/credentials", h.route("admin", func(w http.ResponseWriter, r *http.Request, _ store.Principal) error {
		var in struct {
			Role string `json:"role"`
		}
		if err := decode(w, r, &in, 4096); err != nil {
			return err
		}
		c, err := h.db.Issue(r.Context(), in.Role)
		if err != nil {
			return err
		}
		return write(w, 201, c)
	}))
	mux.HandleFunc("DELETE /v1/credentials/{id}", h.route("admin", func(w http.ResponseWriter, r *http.Request, _ store.Principal) error {
		return empty(w, h.db.Revoke(r.Context(), r.PathValue("id")))
	}))
	mux.HandleFunc("GET /v1/nodes", h.route("admin", func(w http.ResponseWriter, r *http.Request, _ store.Principal) error {
		nodes, err := h.db.Nodes(r.Context())
		if err != nil {
			return err
		}
		return write(w, 200, nodes)
	}))
	mux.HandleFunc("GET /v1/metrics", h.route("admin reader", func(w http.ResponseWriter, r *http.Request, _ store.Principal) error {
		v, err := h.db.Metrics(r.Context())
		if err != nil {
			return err
		}
		return write(w, 200, v)
	}))
	mux.HandleFunc("POST /v1/work/sync", h.route("worker", func(w http.ResponseWriter, r *http.Request, p store.Principal) error {
		var in store.Heartbeat
		if err := decode(w, r, &in, 4096); err != nil {
			return err
		}
		v, err := h.db.Sync(r.Context(), p.ID, in)
		if err != nil {
			return err
		}
		return write(w, 200, v)
	}))
	mux.HandleFunc("PUT /v1/work/attempts/{id}", h.route("worker", func(w http.ResponseWriter, r *http.Request, p store.Principal) error {
		var in struct {
			Pixels []byte `json:"pixels"`
		}
		if err := decode(w, r, &in, 96<<10); err != nil {
			return err
		}
		return empty(w, h.db.Complete(r.Context(), p.ID, r.PathValue("id"), in.Pixels))
	}))
	mux.HandleFunc("POST /v1/jobs", h.route("submitter", func(w http.ResponseWriter, r *http.Request, p store.Principal) error {
		var in work.Spec
		if err := decode(w, r, &in, 4096); err != nil {
			return err
		}
		id, err := h.db.Submit(r.Context(), p.ID, in)
		if err != nil {
			return err
		}
		return write(w, 201, map[string]string{"id": id})
	}))
	mux.HandleFunc("GET /v1/jobs", h.route("submitter", func(w http.ResponseWriter, r *http.Request, p store.Principal) error {
		v, err := h.db.Jobs(r.Context(), p.ID)
		if err != nil {
			return err
		}
		return write(w, 200, v)
	}))
	mux.HandleFunc("GET /v1/jobs/{id}", h.route("submitter", func(w http.ResponseWriter, r *http.Request, p store.Principal) error {
		v, err := h.db.Job(r.Context(), p.ID, r.PathValue("id"))
		if err != nil {
			return err
		}
		return write(w, 200, v)
	}))
	mux.HandleFunc("POST /v1/jobs/{id}/cancel", h.route("submitter", func(w http.ResponseWriter, r *http.Request, p store.Principal) error {
		return empty(w, h.db.Cancel(r.Context(), p.ID, r.PathValue("id")))
	}))
	mux.HandleFunc("DELETE /v1/jobs/{id}", h.route("submitter", func(w http.ResponseWriter, r *http.Request, p store.Principal) error {
		return empty(w, h.db.Delete(r.Context(), p.ID, r.PathValue("id")))
	}))
	mux.HandleFunc("GET /v1/jobs/{id}/result", h.route("submitter", func(w http.ResponseWriter, r *http.Request, p store.Principal) error {
		v, err := h.db.Result(r.Context(), p.ID, r.PathValue("id"))
		if err != nil {
			return err
		}
		return write(w, 200, v)
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		select {
		case h.slots <- struct{}{}:
			defer func() { <-h.slots }()
		default:
			problem(w, 503, "busy")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (h *Handler) route(roles string, fn func(http.ResponseWriter, *http.Request, store.Principal) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || len(token) < 26 || len(token) > 128 {
			problem(w, 401, "credential required")
			return
		}
		check := sha256.Sum256([]byte(token))
		p := store.Principal{Role: "admin"}
		if subtle.ConstantTimeCompare(check[:], h.admin[:]) != 1 {
			var err error
			p, err = h.db.Authenticate(r.Context(), token)
			if errors.Is(err, store.ErrDenied) {
				problem(w, 401, "invalid credential")
				return
			}
			if err != nil {
				h.log.Error("authentication storage unavailable")
				problem(w, 503, "storage unavailable")
				return
			}
		}
		if !strings.Contains(" "+roles+" ", " "+p.Role+" ") {
			problem(w, 403, "credential scope denied")
			return
		}
		err := fn(w, r, p)
		if err == nil {
			return
		}
		switch {
		case errors.Is(err, store.ErrInput):
			problem(w, 400, err.Error())
		case errors.Is(err, store.ErrDenied):
			problem(w, 403, "credential inactive")
		case errors.Is(err, store.ErrNotFound):
			problem(w, 404, "not found")
		case errors.Is(err, store.ErrConflict):
			problem(w, 409, "operation conflicts with current state")
		case errors.Is(err, store.ErrActiveCapacity):
			problem(w, 429, "active queue full; retry after active jobs finish")
		case errors.Is(err, store.ErrHistoryCapacity):
			problem(w, 429, "retained job history full; delete your terminal jobs or contact the operator")
		case errors.Is(err, store.ErrCapacity):
			problem(w, 429, "capacity reached")
		default:
			h.log.Error("request failed", "method", r.Method)
			problem(w, 503, "operation unavailable")
		}
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any, n int64) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, n))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return store.ErrInput
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return store.ErrInput
	}
	return nil
}

func write(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// A disconnected caller may retry through the protocol. Do not emit a
	// second response header after a response write has begun.
	_ = json.NewEncoder(w).Encode(v)
	return nil
}
func problem(w http.ResponseWriter, status int, message string) {
	_ = write(w, status, map[string]string{"error": message})
}
func empty(w http.ResponseWriter, err error) error {
	if err == nil {
		w.WriteHeader(http.StatusNoContent)
	}
	return err
}

type Client struct {
	Base  string
	token string
	HTTP  *http.Client
}
type HTTPError struct {
	Status  int
	Message string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Status, e.Message) }

func Token(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 130))
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(b))
	if len(s) < 26 || len(s) > 128 || strings.ContainsAny(s, " \r\n\t") {
		return "", fmt.Errorf("invalid credential file")
	}
	return s, nil
}

func NewClient(base, token, caFile string) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("coordinator URL must be an HTTPS origin")
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile != "" {
		pool := x509.NewCertPool()
		b, err := os.ReadFile(caFile)
		if err != nil {
			return nil, err
		}
		if !pool.AppendCertsFromPEM(b) {
			return nil, fmt.Errorf("invalid CA file")
		}
		tlsConfig.RootCAs = pool
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.TLSClientConfig = tlsConfig
	tr.MaxConnsPerHost = 8
	client := &http.Client{Transport: tr, Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Client{Base: strings.TrimSuffix(base, "/"), token: token, HTTP: client}, nil
}

func (c *Client) Call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	reader := io.LimitReader(res.Body, MaxResponse+1)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var wire struct {
			Error string `json:"error"`
		}
		if err := json.NewDecoder(io.LimitReader(reader, 512)).Decode(&wire); err != nil {
			wire.Error = http.StatusText(res.StatusCode)
		}
		return &HTTPError{Status: res.StatusCode, Message: wire.Error}
	}
	if out == nil {
		return nil
	}
	b, err := io.ReadAll(reader)
	if err != nil {
		return err
	}
	if len(b) > MaxResponse {
		return fmt.Errorf("response limit exceeded")
	}
	return json.Unmarshal(b, out)
}
