package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"shiphub/internal/docs"
)

type Server struct {
	Docs      *docs.Service
	Token     func() string
	PublicURL string
	Dev       bool
	Context   context.Context
	mu        sync.Mutex
	sessions  map[string]*session
}

type session struct {
	events  chan []byte
	done    chan struct{}
	project string
}

func requestProject(r *http.Request) string {
	if p := strings.TrimSpace(r.URL.Query().Get("project")); p != "" {
		return p
	}
	return strings.TrimSpace(r.URL.Query().Get("project_id"))
}

func (s *Server) authorized(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	if origin := r.Header.Get("Origin"); origin != "" {
		u, _ := url.Parse(s.PublicURL)
		allowed := u != nil && origin == u.Scheme+"://"+u.Host
		if !allowed && !(s.Dev && (origin == "http://localhost:5173" || origin == "http://127.0.0.1:5173")) {
			http.Error(w, "invalid Origin", http.StatusForbidden)
			return false
		}
	}
	auth := strings.Fields(r.Header.Get("Authorization"))
	if len(auth) != 2 || !strings.EqualFold(auth[0], "Bearer") || s.Token == nil {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	expected := s.Token()
	actualHash, expectedHash := sha256.Sum256([]byte(auth[1])), sha256.Sum256([]byte(expected))
	if expected == "" || subtle.ConstantTimeCompare(actualHash[:], expectedHash[:]) != 1 {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

func (s *Server) Streamable(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if version := r.Header.Get("MCP-Protocol-Version"); version != "" && !supports(version) {
		http.Error(w, "unsupported MCP protocol version", http.StatusBadRequest)
		return
	}
	reply, ok := s.post(w, r, requestProject(r))
	if !ok {
		return
	}
	if reply == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(reply)
}

func (s *Server) post(w http.ResponseWriter, r *http.Request, defaultProject string) (*response, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		http.Error(w, "MCP request unreadable or too large", http.StatusRequestEntityTooLarge)
		return nil, false
	}
	return s.execute(r.Context(), raw, defaultProject), true
}

func (s *Server) SSE(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	var nonce [24]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	id := base64.RawURLEncoding.EncodeToString(nonce[:])
	stream := &session{events: make(chan []byte, 16), done: make(chan struct{}), project: requestProject(r)}
	s.mu.Lock()
	if len(s.sessions) >= 32 {
		s.mu.Unlock()
		http.Error(w, "too many SSE connections", http.StatusServiceUnavailable)
		return
	}
	if s.sessions == nil {
		s.sessions = make(map[string]*session)
	}
	s.sessions[id] = stream
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.sessions, id)
		close(stream.done)
		s.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	write := func(event string, data []byte) bool {
		_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
		if err == nil {
			err = controller.Flush()
		}
		_ = controller.SetWriteDeadline(time.Time{})
		return err == nil
	}
	if !write("endpoint", []byte("/mcp/messages?session_id="+id)) {
		return
	}
	var shutdown <-chan struct{}
	if s.Context != nil {
		shutdown = s.Context.Done()
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-shutdown:
			return
		case <-r.Context().Done():
			return
		case message := <-stream.events:
			if !write("message", message) {
				return
			}
		case <-ticker.C:
			_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
			_, err := io.WriteString(w, ": heartbeat\n\n")
			if err != nil || controller.Flush() != nil {
				return
			}
			_ = controller.SetWriteDeadline(time.Time{})
		}
	}
}

func (s *Server) Messages(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	s.mu.Lock()
	stream := s.sessions[r.URL.Query().Get("session_id")]
	s.mu.Unlock()
	if stream == nil {
		http.Error(w, "unknown SSE session", http.StatusNotFound)
		return
	}
	defaultProject := stream.project
	if q := requestProject(r); q != "" {
		defaultProject = q
	}
	reply, ok := s.post(w, r, defaultProject)
	if !ok {
		return
	}
	if reply != nil {
		data, err := json.Marshal(reply)
		if err != nil {
			http.Error(w, "unavailable", http.StatusInternalServerError)
			return
		}
		select {
		case <-stream.done:
			http.Error(w, "unknown SSE session", http.StatusNotFound)
			return
		default:
		}
		select {
		case stream.events <- data:
		case <-stream.done:
			http.Error(w, "unknown SSE session", http.StatusNotFound)
			return
		default:
			http.Error(w, "SSE queue is full", http.StatusServiceUnavailable)
			return
		}
	}
	w.WriteHeader(http.StatusAccepted)
}
