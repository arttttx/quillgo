package main

import (
	stdlog "log"
	"log/slog"
	"os"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	data, err := os.ReadFile("x")
	if err != nil {
		stdlog.Fatal(err)
	}

	log.Info("read", "n", len(data))
}
