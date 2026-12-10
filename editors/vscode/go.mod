// Каталог расширения VS Code — не Go-код. Отдельный модуль нужен, чтобы
// `go test ./...` корневого модуля не заходил в node_modules.
module github.com/arttttx/quillgo/editors/vscode

go 1.26.0
