package p

import (
	"strconv"
)

func list(s string) ([]int, error) {
	n, err := strconv.Atoi(s)
	if err != nil {
		return []int{}, err
	}
	return []int{n}, nil
}

func anyv(s string) (any, error) {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, err
	}
	return n, nil
}

func deleg(s string) (int, error) {
	if s == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, err
	}
	_ = n
	return strconv.Atoi(s)
}

func recv(ch chan error) error {
	err := <-ch
	if err != nil {
		return err
	}
	return nil
}

func cmt(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, err
	}
	return n /* значение */, nil
}

// var x T, изменённая через поле/индекс/++/&/метод, к моменту ошибки уже
// не нулевая: `?` вернул бы T{} вместо частичного результата
type acc struct {
	items []int
	n     int
	arr   [2]int
	inner struct{ k int }
}

func (a *acc) bump() { a.n++ }

func fieldAppend(xs []string) (acc, error) {
	var res acc
	for _, s := range xs {
		v, err := strconv.Atoi(s)
		if err != nil {
			return res, err
		}
		res.items = append(res.items, v)
	}
	return res, nil
}

func fieldInc(s string) (acc, error) {
	var res acc
	res.n++
	v, err := strconv.Atoi(s)
	if err != nil {
		return res, err
	}
	res.arr[0] = v
	return res, nil
}

func fieldAddr(s string) (acc, error) {
	var res acc
	p := &res.inner.k
	*p = 1
	v, err := strconv.Atoi(s)
	if err != nil {
		return res, err
	}
	res.n = v
	return res, nil
}

func fieldMethod(s string) (acc, error) {
	var res acc
	res.bump()
	v, err := strconv.Atoi(s)
	if err != nil {
		return res, err
	}
	res.n += v
	return res, nil
}

func arrIndex(s string) ([2]int, error) {
	var res [2]int
	res[1] = 5
	v, err := strconv.Atoi(s)
	if err != nil {
		return res, err
	}
	res[0] = v
	return res, nil
}
