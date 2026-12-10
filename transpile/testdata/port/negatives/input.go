package p

import (
	"errors"
	"log"
	"os"
	"strconv"
)

// всё ниже должно остаться обычным Go (с точностью до сигнатур)

func deferUse(p string) (f *os.File, err error) { // именованные результаты
	f, err = os.Open(p)
	return
}

func closure(p string) ([]byte, error) {
	b, err := os.ReadFile(p)
	defer func() {
		if err != nil {
			log.Println(err)
		}
	}()
	if err != nil {
		return nil, err
	}
	return b, nil
}

func retry(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil {
		n, err = strconv.Atoi("0" + s)
	}
	if err != nil {
		return 0, err
	}
	return n, nil
}

func wrapped(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, errors.Join(err, errors.New("bad"))
	}
	return n, nil
}

func fallthroughMatch(p string) error {
	err := os.Remove(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			log.Println("missing") // без return: дальше был бы проброс
		}
		return err
	}
	return nil
}

func value() error { return errors.New("value, not failure") }
