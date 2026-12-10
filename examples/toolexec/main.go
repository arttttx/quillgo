//go:build qgo

// ?-синтаксис прямо в .go файле. Обычный `go build` этот пакет пропускает
// (build tag), а собирается он так:
//
//	go install ./cmd/qgo
//	go run -tags qgo -toolexec qgo ./examples/toolexec
package main

import (
	"fmt"
	"os"
	"strconv"
)

func double(s string)? int {
	n := strconv.Atoi(s)?
	return n * 2
}

func main()? {
	arg := "21"
	if len(os.Args) > 1 {
		arg = os.Args[1]
	}
	fmt.Println(double(arg)?)
}
