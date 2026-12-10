package main

import (
	"log/slog"
	"os"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	data, err := os.ReadFile("x")
	if err != nil {
		panic(err)
	}

	log.Info("read", "n", len(data))
}
