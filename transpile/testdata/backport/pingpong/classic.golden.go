// Ping-pong веб-сервер на QuillGo.
//
//	GET  /ping               -> {"reply":"pong","count":1}
//	POST /ping {"message":"ping"}
//	GET  /ping?msg=hello     -> 400 expected "ping", got "hello"
//	GET  /health             -> ok
//	POST /users {"name":"bob"} -> 201 {"name":"bob"}  (повтор -> 409)
//	GET  /users/bob          -> 200 / 404
package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
)

type PingRequest struct {
	Message string `json:"message"`
}

type PongResponse struct {
	Reply string `json:"reply"`
	Count int64  `json:"count"`
}

// httpError — ошибка с HTTP-статусом.
type httpError struct {
	code int
	msg  string
}

func (e *httpError) Error() string { return e.msg }

func badRequest(format string, args ...any) error {
	return &httpError{code: http.StatusBadRequest, msg: fmt.Sprintf(format, args...)}
}

// Sentinel-ошибки. httpError внутри цепочки %w находит errors.As в wrap().
var (
	ErrBadJSON      = &httpError{code: http.StatusBadRequest, msg: "invalid json"}
	ErrUserNotFound = &httpError{code: http.StatusNotFound, msg: "user not found"}
	ErrUserExists   = &httpError{code: http.StatusConflict, msg: "user already exists"}
	ErrDuplicate    = errors.New("duplicate key")
)

// handler — ?-тип: на деле func(http.ResponseWriter, *http.Request) error.
type handler func(w http.ResponseWriter, r *http.Request) error

// wrap — единственное место, где ошибка обрабатывается явно:
// превращаем её в HTTP-ответ.
func wrap(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := h(w, r); err != nil {
			code := http.StatusInternalServerError
			var he *httpError
			if errors.As(err, &he) {
				code = he.code
			}
			log.Printf("%s %s -> %d: %v", r.Method, r.URL.Path, code, err)
			http.Error(w, err.Error(), code)
		}
	}
}

var pings atomic.Int64

func decode(r *http.Request) (PingRequest, error) {
	if r.Method == http.MethodGet {
		msg := r.URL.Query().Get("msg")
		if msg == "" {
			msg = "ping"
		}
		return PingRequest{Message: msg}, nil
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20)) // обернуть сообщением
	if err != nil {
		return PingRequest{}, fmt.Errorf("read body: %w", err)
	}

	var req PingRequest

	err = json.Unmarshal(body, &req) // обернуть sentinel'ом -> 400
	if err != nil {
		return PingRequest{}, fmt.Errorf("%w: %w", ErrBadJSON, err)
	}

	return req, nil
}

func pong(req PingRequest) (PongResponse, error) {
	if !strings.EqualFold(strings.TrimSpace(req.Message), "ping") {
		err := badRequest("expected %q, got %q", "ping", req.Message)
		if err != nil {
			return PongResponse{}, err
		}
	}
	return PongResponse{Reply: "pong", Count: pings.Add(1)}, nil
}

func writeJSON(w http.ResponseWriter, v any) error {
	w.Header().Set("Content-Type", "application/json")

	return json.NewEncoder(w).Encode(v)
}

func handlePing(w http.ResponseWriter, r *http.Request) error {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		return &httpError{code: http.StatusMethodNotAllowed, msg: "use GET or POST"}
	}
	// три строки вместо трёх `if err != nil { return err }`

	req, err := decode(r)
	if err != nil {
		return err
	}

	resp, err := pong(req)
	if err != nil {
		return err
	}

	return writeJSON(w, resp)
}

// ---------------------------------------------------------------- пользователи

type User struct {
	Name string `json:"name"`
}

// DB — игрушечное хранилище с «настоящими» ошибками database/sql.
type DB struct {
	mu    sync.Mutex
	users map[string]User
}

func (db *DB) Get(name string) (User, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	u, ok := db.users[name]
	if !ok {
		return User{}, sql.ErrNoRows
	}
	return u, nil
}

func (db *DB) Insert(u User) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	if u.Name == "" {
		return errors.New("empty name")
	}
	if _, ok := db.users[u.Name]; ok {
		return fmt.Errorf("%w: %w", ErrDuplicate, fmt.Errorf("users.name=%q", u.Name))
	}
	db.users[u.Name] = u
	return nil
}

var db = &DB{users: map[string]User{}}

func handleGetUser(w http.ResponseWriter, r *http.Request) error {
	user, err := db.Get(r.PathValue("name"))
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return ErrUserNotFound // полный кортеж (тут только error) — как есть
		default:
			return err
		}
	}

	return writeJSON(w, user)
}

func handleCreateUser(w http.ResponseWriter, r *http.Request) error {
	var u User

	err := json.NewDecoder(r.Body).Decode(&u)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBadJSON, err)
	}

	if err := db.Insert(u); err != nil {
		switch {
		case errors.Is(err, ErrDuplicate):
			return ErrUserExists
		default: // всё остальное — 500 с контекстом
			return fmt.Errorf("insert user: %w", err)
		}
	}

	w.WriteHeader(http.StatusCreated)

	return writeJSON(w, u)
}

// main()? — любая ошибка (например, занятый порт) превращается в panic.
func main() {
	addr := ":8080"
	if v := os.Getenv("ADDR"); v != "" {
		addr = v
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/ping", wrap(handlePing))
	mux.HandleFunc("GET /users/{name}", wrap(handleGetUser))
	mux.HandleFunc("POST /users", wrap(handleCreateUser))
	mux.HandleFunc("/health", wrap(func(w http.ResponseWriter, r *http.Request) error {
		var err error
		_, err = fmt.Fprintln(w, "ok")
		if err != nil {
			return err
		}
		return nil
	}))

	log.Printf("qgo ping-pong listening on %s", addr)

	err := http.ListenAndServe(addr, mux)
	if err != nil {
		log.Fatal(err)
	}
}
