package main

import (
	"fmt"
	"log"
	"os"
	"strconv"
)

type Config struct{ Port int }

func First[T any](xs []T) (T, error) {
	var zero T

	if len(xs) == 0 {
		return zero, fmt.Errorf("empty")
	}
	return xs[0], nil
}

func load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}

	port, err := strconv.Atoi(string(data))
	if err != nil {
		return Config{}, err
	}

	return Config{Port: port}, nil
}

func sum(a, b string) (int, error) {
	atoi, err := strconv.Atoi(a)
	if err != nil {
		return 0, err
	}

	atoi2, err := strconv.Atoi(b)
	if err != nil {
		return 0, err
	}

	return atoi + atoi2, nil
}

func keepsOwnErr(p string) (string, error) {
	err := os.Remove(p) // своя err пользователя

	data, readFileErr := os.ReadFile(p)
	if readFileErr != nil {
		return "", readFileErr
	}

	if err != nil {
		return "removed-failed:" + string(data), nil
	}
	return string(data), nil
}

func main() {
	cfg, err := load("cfg")
	if err != nil {
		log.Fatal(err)
	}

	sum2, err := sum("1", "2")
	if err != nil {
		log.Fatal(err)
	}

	first, err := First([]int{1})
	if err != nil {
		log.Fatal(err)
	}

	fmt.Println(cfg, sum2, first)

	_, err = keepsOwnErr("x")
	if err != nil {
		log.Fatal(err)
	}
}
