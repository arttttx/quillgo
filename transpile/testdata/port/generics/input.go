package p

import (
	"errors"
	"strconv"
)

var ErrEmpty = errors.New("empty")

// var zero T — нулевое значение параметра типа
func First[T any](xs []T) (T, error) {
	var zero T
	if len(xs) == 0 {
		return zero, ErrEmpty
	}
	return xs[0], nil
}

func Map[T, U any](xs []T, f func(T) (U, error)) ([]U, error) {
	out := make([]U, 0, len(xs))
	for _, x := range xs {
		u, err := f(x)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, nil
}

type Parser func(string) (int, error)

func parseAll(ss []string) ([]int, error) {
	return Map(ss, func(s string) (int, error) {
		n, err := strconv.Atoi(s)
		if err != nil {
			return 0, err
		}
		return n, nil
	})
}

func pick[T any](xs []T, i int) (T, error) {
	var zero T
	v, err := First(xs[i:])
	if err != nil {
		return zero, err
	}
	return v, nil
}
