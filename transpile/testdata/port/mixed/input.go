package main

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"
)

var ErrNotFound = errors.New("not found")
var ErrParse = errors.New("parse")

type Config struct{ Port int }

type Store interface {
	Get(id int) (string, error)
	Close() error
}

// простой проброс, обёртка сообщением и sentinel
func load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	port, err := strconv.Atoi(string(data))
	if err != nil {
		return Config{}, fmt.Errorf("%w: %w", ErrParse, err)
	}
	return Config{Port: port}, nil
}

// только error
func save(path string, c Config) error {
	if err := os.WriteFile(path, []byte(strconv.Itoa(c.Port)), 0o644); err != nil {
		return err
	}
	return nil
}

// errors.Is -> match-блок
func find(db *sql.DB, id int) (string, error) {
	var name string
	err := db.QueryRow("SELECT name FROM t WHERE id = ?", id).Scan(&name)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", err
	}
	return name, nil
}

// НЕЛЬЗЯ: частичное значение при ошибке
func partial(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil {
		return -1, err
	}
	return n, nil
}

// НЕЛЬЗЯ: err используется после проверки
func logged(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil {
		log.Println("bad input:", err)
		return 0, err
	}
	return n, nil
}

// НЕЛЬЗЯ: произвольный формат
func custom(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return b, nil
}

// НЕЛЬЗЯ: именованные результаты
func named(s string) (n int, err error) {
	n, err = strconv.Atoi(s)
	return
}

func main() {
	c, err := load("app.cfg")
	if err != nil {
		panic(err)
	}
	fmt.Println(c)
	if err := save("app.cfg", c); err != nil {
		log.Fatal(err)
	}
}
