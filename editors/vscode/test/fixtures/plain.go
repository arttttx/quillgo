package main

import (
	"fmt"
	"net/http"

	"example.com/app/internal/counter"
	"example.com/app/internal/httpapi"
)

type Server struct {
	svc  *counter.Service
	mux  *http.ServeMux
	name string
}

func New(addr string, n int) (*Server, error) {
	svc := &counter.Service{Name: "x", Limit: 10}
	h := httpapi.New(svc)
	var s Server = Server{svc: svc}
	s.mux = http.NewServeMux()
	s.mux.Handle("/", h)
	x := counter.Max(n, 3)
	_ = []counter.Item{{ID: 1}}
	m := map[string]*counter.Service{}
	fmt.Println(x, m, len(addr), s.name)
	return &s, nil
}

func (s *Server) Run() error {
	return http.ListenAndServe(":8080", s.mux)
}
