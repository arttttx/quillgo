//go:build qgo

// Обычный .go файл с тегом qgo: оператор ? работает и здесь.
// Обычный `go build` этот файл не видит; `qgo build` транспилирует его на месте.

package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

var (
	errBadJSON      = errors.New("malformed JSON body")
	errBodyTooLarge = errors.New("request body too large")
)

// decodeJSON читает ровно один JSON-объект без неизвестных полей.
func decodeJSON(r *http.Request, dst any)? {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	classifyDecode(dec.Decode(dst))?
	if dec.More() {
		fmt.Errorf("%w: unexpected data after the JSON object", errBadJSON)?
	}
}

func classifyDecode(err error) error {
	var tooLarge *http.MaxBytesError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &tooLarge):
		return fmt.Errorf("%w: limit is %d bytes", errBodyTooLarge, tooLarge.Limit)
	default:
		return fmt.Errorf("%w: %v", errBadJSON, err)
	}
}
