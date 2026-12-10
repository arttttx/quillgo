# bookshelf — сервис каталога книг на QuillGo + SQLite

Пример «как в проде»: многопакетная структура, слои, транзакции, единая обработка ошибок, middleware, graceful shutdown и тесты. Код на QuillGo: оператор `?` вместо `if err != nil { return ..., err }`.

```
cmd/server/main.qgo        точка входа: конфиг, логгер, БД, HTTP-сервер, graceful shutdown
internal/config/           флаги + переменные окружения BOOKSHELF_*
internal/domain/           модели и доменные ошибки (ErrNotFound, ErrConflict, ValidationError)
internal/store/            SQLite (database/sql + modernc.org/sqlite без cgo), миграции (embed), транзакции
internal/service/          бизнес-логика: нормализация, валидация, отзыв + рейтинг в одной транзакции
internal/httpapi/          роутер (ServeMux Go 1.22), обработчики, middleware, ошибки по RFC 7807
```

## Запуск

```sh
go install github.com/arttttx/quillgo/cmd/qgo@latest
cd examples/bookshelf
qgo run ./cmd/server -addr :8080 -db bookshelf.db
qgo test ./...
```

Настройки задаются флагами или переменными окружения (флаг важнее):

| Флаг | Переменная | По умолчанию |
|---|---|---|
| `-addr` | `BOOKSHELF_ADDR` | `:8080` |
| `-db` | `BOOKSHELF_DB` | `bookshelf.db` |
| `-request-timeout` | `BOOKSHELF_REQUEST_TIMEOUT` | `5s` |
| `-shutdown-timeout` | `BOOKSHELF_SHUTDOWN_TIMEOUT` | `10s` |
| `-max-body` | `BOOKSHELF_MAX_BODY` | `1048576` |
| `-log-level` | `BOOKSHELF_LOG_LEVEL` | `info` |

## API

```sh
curl -d '{"title":"Dune","author":"Frank Herbert","isbn":"978-0441013593","year":1965}' localhost:8080/books   # 201 + Location
curl localhost:8080/books/1                                   # 200
curl 'localhost:8080/books?author=Frank%20Herbert&q=dun&min_rating=3&limit=10&offset=0'
curl -X PUT -d '{...}' localhost:8080/books/1                 # 200 / 409 при занятом ISBN
curl -X DELETE localhost:8080/books/1                         # 204 (отзывы удаляются каскадно)
curl -d '{"rating":5,"body":"Classic"}' localhost:8080/books/1/reviews   # 201, рейтинг книги пересчитан
curl localhost:8080/books/1/reviews
curl localhost:8080/healthz ; curl localhost:8080/readyz      # readyz проверяет БД
```

Ошибки возвращаются как `application/problem+json`:

```json
{"type":"/problems/validation","title":"Validation failed","status":400,"instance":"/books",
 "request_id":"7f8f0f598cb0f7e5","errors":{"isbn":"must contain 10 or 13 digits","title":"is required"}}
{"type":"/problems/conflict","title":"Conflict","status":409,
 "detail":"conflict: a book with ISBN 9780441013593 already exists","instance":"/books","request_id":"72e05c92df45589d"}
```

Статусы: валидация и неверный JSON — 400, слишком большое тело — 413, не найдено — 404, конфликт — 409, БД недоступна или таймаут — 503, остальное — 500 (детали только в логе).

## Где какие возможности QuillGo

| Возможность | Где |
|---|---|
| `func main()?`: ошибка запуска завершает процесс паникой с контекстом | `cmd/server/main.qgo` |
| `x := f()? "контекст"`: обёртка `fmt.Errorf("контекст: %w", err)` | `store.Open`, `scanBook`, `CreateBook`, `main` |
| `f()? ErrX`: обёртка sentinel-ошибкой | `config.Load` (`? ErrInvalid`), `ready` (`? errNotReady`) |
| `f()? domain.Invalid(...)`: sentinel из вызова, `errors.As` находит `*ValidationError` | `pathID`, `queryInt`, `queryFloat` |
| `x := f()? { sql.ErrNoRows: ... }`: сопоставление через `errors.Is` | `GetBook`, `GetReview` (store), `CreateBook`, `UpdateBook` (service) |
| `? { default: ... }`: очистка ресурса перед пробросом | `store.Open` закрывает пул, если миграции упали |
| `return f()? {...}`: return с match-блоком | `GetBook`, `GetReview` |
| `?` внутри выражений: hoisting с сохранением порядка | `writeJSON(w, 200, a.svc.GetBook(ctx, id)?)?`, поля composite literal в `listBooks`, `if res.RowsAffected()? == 0` |
| `err?`, `notFound(...)?`: явный возврат ошибки | `UpdateBook`, `AddRating`, `decodeJSON`, `config.Load` |
| `?` в типе функции: `type handlerFunc func(w, r)?` и `func(q *Queries)?` | адаптер `handle`, `WithTx` |
| вызов без значения, когда функция возвращает `(T, error)` | `q.GetBook(ctx, id)?` в транзакции `AddReview`, `ExecContext(...)?` в миграциях |
| `.go` с `//go:build qgo`: `?` в обычном Go-файле | `internal/httpapi/json.go` |
| смешивание с обычным Go в одном пакете | `internal/httpapi/middleware.go` |

`?` в SQL-строках (`WHERE id = ?`) и в тексте не трогается: транспайлер работает по токенам.

## Сколько кода экономит QuillGo

Сравнение `.qgo` с результатом `qgo backport` (стиль `elegant`, тот же функционал, обычный Go, проходит `go vet` и `go test`):

| | QuillGo | Go | экономия |
|---|---|---|---|
| строки (prod-код) | 965 | 1326 | **−27%** |
| непустые строки | 827 | 1123 | −26% |
| байты | 30 428 | 36 806 | −17% |
| блоки `if err != nil` | 0 | 53 | −53 |

Больше всего экономят слои с плотной обработкой ошибок: HTTP-обработчики (`books.qgo` −33%, `reviews.qgo` −30% по байтам), store (`reviews.qgo` −30%, `books.qgo` −25%), service (−22%). В `domain`, `problem.qgo` и тестах экономии нет: там нет проброса ошибок, и они написаны на обычном Go.

## Замечания

- `go mod tidy` не видит импортов в `.qgo` и удаляет зависимость драйвера. Добавляйте её через `go get modernc.org/sqlite`.
- Драйвер `modernc.org/sqlite` выбран, потому что cgo-файлы не могут содержать `?`.
