# Приёмка KLI-Map

Соберите кандидат в новой папке. Проверьте SHA по PR. Команда запуска указывает на только что собранный файл.

При локальной передаче можно сразу открыть папку рабочего checkout и начать с `git rev-parse HEAD`.

## Windows PowerShell

~~~powershell
git clone --branch final-v1-polish https://github.com/Koshling/kli-map.git kli-map-rc
Set-Location kli-map-rc
git rev-parse HEAD
go version
gofmt -l cmd internal
go test ./...
go vet ./...
go build -trimpath -o .\kli-map-rc.exe ./cmd/kli-map
.\kli-map-rc.exe --demo --seed=42
.\kli-map-rc.exe
~~~

## Fedora

~~~sh
git clone --branch final-v1-polish https://github.com/Koshling/kli-map.git kli-map-rc
cd kli-map-rc
git rev-parse HEAD
go version
gofmt -l cmd internal
go test ./...
go test -race ./...
go vet ./...
go build -trimpath -o ./kli-map-rc ./cmd/kli-map
./kli-map-rc --demo --seed=42
./kli-map-rc
~~~

## Что проверить в терминале

1. Сравните мир и континент при seed 7, 42 и 99. Попробуйте Grow и запуск с `--geometry=voronoi`. Проверьте характер границ разных томов, читаемость заливок и сохранение берега при смене графики.
2. В демо наведитесь на Archives. ЛКМ открывает каталог, Backspace возвращает наверх, ПКМ показывает данные. На воде ПКМ открывает легенду. Для совмещённых маркеров используйте Tab и Enter. Откройте Empty, закройте окно, проверьте возврат.
3. Переключите S трижды, A дважды. Измените размер окна от 80×24 до 240×66 и обратно. Проверьте подписи, выбор курсором, светлый фон с `--light`, монохром с `--no-color`, переходы и фон воды.
4. В реальном режиме сверяйте выбранные имена и размеры с тестовым каталогом. В ограниченном снимке введите часть имени после / и нажмите Tab. Убедитесь, что Enter открывает пропущенную директорию. Попробуйте Esc во время поиска или обследования.
5. Нажмите R внутри каталога, вернитесь к миру до окончания обхода. Удалите или переименуйте только свой временный тестовый каталог, затем обновите. Повторите с `--refresh=30s`. Проверьте границы, выбор, время последнего обследования и работоспособность после отмены.
6. Проверьте появление и штатное извлечение съёмного накопителя при открытой карте и панели. На Fedora с Btrfs проверьте список точек монтирования. Обход выбирает один корень тома и может не охватить соседние подтома.
7. Измените seed через G в демо. В реальном режиме G и Enter сохраняют seed в профиле. Проверьте повторный запуск и приоритет явного `--seed`.
8. Завершите по Q и Ctrl+C из карты, панели и во время обхода. В исходной оболочке проверьте ввод, курсор, цвета и поведение мыши. Для отчёта достаточно ОС, терминала, seed и шагов на синтетических данных.
9. Запустите атлас повторно после обследования. Проверьте появление стран с пометкой `cached`, вход в континент во время обновления и исчезновение пометки после свежего обхода. Сравните с `--no-cache`. Сведения о расположении файлов и удалении кэша есть в README.

## Сборки из одного checkout

В PowerShell запустите в отдельной сессии из каталога исходников.

~~~powershell
$env:CGO_ENABLED = "0"
foreach ($target in "windows/amd64", "linux/amd64", "linux/arm64") {
    $env:GOOS, $env:GOARCH = $target.Split("/")
    $name = "kli-map-$env:GOOS-$env:GOARCH"
    if ($env:GOOS -eq "windows") { $name += ".exe" }
    go build -trimpath -o $name ./cmd/kli-map
    if ($LASTEXITCODE) { break }
}
~~~

~~~sh
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o kli-map-windows-amd64.exe ./cmd/kli-map
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o kli-map-linux-amd64 ./cmd/kli-map
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o kli-map-linux-arm64 ./cmd/kli-map
~~~

Флаг `-trimpath` убирает локальные пути сборки. Таблицы символов и отладочная информация остаются в бинарнике.
