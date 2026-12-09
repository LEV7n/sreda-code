# Второй этап: отчёт по системным контрактам

Дата: 2026-12-09. Рабочая папка: `/run/media/freedom/Data/Projects/sreda-code/`.
В этом этапе рабочий runtime сохранён, изменены только необходимые точки интеграции.
Публичные контракты не заморожены. LICENSE и go.mod не изменялись.

## Реализовано

- Централизованный Path Resolver: четыре пользовательских XDG-каталога,
  config/data search dirs, игнорирование относительных XDG-путей, приоритет пользователя.
- JSON Document на encoding/json с сохранением неизвестных вложенных полей
  и чисел без потери точности; исторический profile draft/0 продолжает читаться.
- Восемь встроенных JSON Schema и валидатор используемого подмножества keywords.
- Store.Update с межпроцессным flock, валидацией до записи, last-good backup,
  fsync, атомарным rename и проверкой ошибок. Повреждённые файлы не заменяются.
- Публичные `sreda.paths@draft/0`, `sreda.config@draft/0` и методы SDK.
  Владельца определяет RPC-сеанс. Настройки сохраняются после Detach/Attach.
- Команды `paths`, `doctor`, `config init`, `config validate FILE`.
  CLI использует timeout_ms из core config, без файла сохраняет прежний default.
- Три проверяемых JSON-шаблона будущих продуктовых профилей; старый development
  profile и исторический wire-клиент сохранены.

## Архитектурные решения

[Решение 0002](DECISION-0002-SYSTEM-CONFIGURATION.md) фиксирует исправленные
противоречия и разделение ответственности. Пути и конфигурация — службы ядра,
Settings/Profiles/Module Manager — модули. CLI не считается TUI.
Декларация модулей, установка, доверие и runtime state разделены в проекте.
Lock не разрешает автообновление и не является trust grant.

Конституция и AGENTS.md дополнены по прямому заданию владельца. Исторический
профиль теперь допускает аддитивные поля; typed runtime view никогда не используется
для перезаписи исходной конфигурации. Все новые форматы остаются draft.
Правила XDG сверены с [официальной спецификацией](https://specifications.freedesktop.org/basedir/latest/).

## Проверки

Успешно выполнены форматирование, `go vet ./...`, обычные тесты
`go test -v ./... -count=1 -timeout 120s` и аналогичный полный запуск с `-race`.
Гонок не обнаружено. Зависимости вне стандартной библиотеки Go не добавлялись.
Фактический компилятор: go1.27.4-X:nodwarf5, Linux amd64; минимум в go.mod — 1.23.0.

Новые тесты проверяют XDG default/override/search, отсутствие записи при resolve,
обход путей, неизвестные поля и большие числа, точные JSON-integer значения,
повторные ключи, глубину, UTF-8, неизвестные schema IDs, запрет неявной миграции,
отказ записи поверх повреждённого файла, backup и режим 0600.

Проверены конкурентные writers/readers и обновления из трёх отдельных процессов,
отмена ожидания lock, запрет симлинков, идемпотентный init, исторический fixture,
шаблоны профилей и отсутствие утечек дескрипторов после обновлений.
Реальные module-процессы проверяют новые RPC-службы, владение и сохранность
настроек после Detach/Attach; undeclared capability отклоняется.
Старые тесты жизненного цикла, аварий, изоляции и wire-совместимости проходят.

Собранный CLI проверен в изолированных временных XDG-каталогах, без изменения
реальной пользовательской конфигурации. paths/doctor не создают файлов;
повторный init не меняет байты или mtime; схемы валидируются; продуктовый template
не запускается как runtime profile; повреждённый config не перезаписывается.
Запланированные команды возвращают ошибку без запуска кода. Старый demo.cli работает.

## Контроль ресурсов

| Сценарий | Обычная сборка | Race-сборка |
| --- | ---: | ---: |
| 100 изменений конфигурации: FD до → после | 6 → 6 | 6 → 6 |
| Остаточные временные файлы записи | 0 | 0 |
| 100 Attach/Detach: среднее время | 4.356250 ms | 16.720823 ms |
| FD runtime до → после | 6 → 6 | 6 → 6 |
| Goroutine до → после | 2 → 2 | 2 → 2 |
| Дочерние процессы до → после | 0 → 0 | 0 → 0 |
| HeapAlloc до → после, байт | 1 081 944 → 1 079 352 | 1 037 224 → 1 076 040 |

После каждого Detach учтённые временные ресурсы равны нулю; постоянная
конфигурация сохраняется намеренно. Heap после GC изменился на -2592 байта
и +38816 байт соответственно. Короткий замер не доказывает отсутствие любых
утечек; длительный stress-тест и CPU/RSS по модулям остаются отдельной работой.
Интеграционным тестам в текущей среде требовалось разрешение на локальные Unix
socketpair/процессы, использовался отдельный временный кэш Go. Сеть не использовалась.

## Спроектировано, но пока не реализовано

Reconciler и раздельный inventory, загрузка/целостность пакетов, локальное
доверие и permissions, export/import, обновление поколений и rollback,
управление живым runtime из отдельных CLI-процессов, TUI/GUI и остальные
системные модули. Подробные сценарии и CLI-таблица находятся
в [SYSTEM_CONTRACTS.md](SYSTEM_CONTRACTS.md). tcell предварительно рассмотрен,
но библиотека и её версия не утверждены и в go.mod не добавлены.

## Известные ограничения

Валидатор обслуживает только встроенные схемы и перечисленные keywords,
а не все возможности JSON Schema 2020-12. Неизвестная версия отклоняется
без изменения исходника. Стабильных исторических схем пока не публиковалось;
регрессия проверяется на существующем draft/0, без заявления о стабильности.

Атомарность — на один файл, не на весь каталог. Инициализация может быть
частичной и безопасно повторяется. Восстановление backup пока ручное.
При ошибке directory fsync после rename commit уже мог произойти и это явно
отражается в ошибке. Flock не защищает от стороннего редактора, который его
игнорирует. Это не файловая песочница от вредоносного процесса того же пользователя.

Постоянные XDG-пути реализованы; временный runtime-каталог пока использует
прежний MkdirTemp, без XDG_RUNTIME_DIR. Метрики CPU/RSS/thread/FD/startup для
Resource Monitor пока не добавлены, неизвестные значения не подменены нулями.
Лицензия и UI toolkit остаются открытыми.

## Рекомендуемый следующий этап

Сначала read-only `sync --plan`: локальный inventory, точные lock-версии,
checksum и понятный план раздельных состояний, без сети и исполнения импортов.
Затем trust store, загрузка из подтверждённых источников и транзакция поколения
с воспроизводимым rollback. После проверки этого слоя — документная модель
и отдельный небольшой TUI-прототип. Не замораживать публичные контракты заранее.

## Изменённые и добавленные файлы

- `AGENTS.md`
- `README.md`
- `cmd/sreda/main.go`
- `cmd/sreda/system.go`
- `cmd/sreda/system_test.go`
- `docs/ARCHITECTURE.md`
- `docs/CONFIGURATION.md`
- `docs/CONSTITUTION.md`
- `docs/DECISION-0002-SYSTEM-CONFIGURATION.md`
- `docs/MINIMAL_CORE_PLAN.md`
- `docs/MODULE_API_DRAFT.md`
- `docs/SYSTEM_CONTRACTS.md`
- `docs/SYSTEM_VALIDATION.md`
- `internal/config/config_test.go`
- `internal/config/json.go`
- `internal/config/module.go`
- `internal/config/schema.go`
- `internal/config/schemas/config-draft0.json`
- `internal/config/schemas/environment-profile-draft0.json`
- `internal/config/schemas/module-config-draft0.json`
- `internal/config/schemas/module-draft0.json`
- `internal/config/schemas/modules-draft0.json`
- `internal/config/schemas/modules-lock-draft0.json`
- `internal/config/schemas/profile-draft0.json`
- `internal/config/schemas/repositories-draft0.json`
- `internal/config/store_linux.go`
- `internal/kernel/registry.go`
- `internal/kernel/runtime_linux.go`
- `internal/kernel/runtime_test.go`
- `internal/kernel/services.go`
- `internal/kernel/system_test.go`
- `internal/systempaths/paths.go`
- `internal/systempaths/paths_test.go`
- `profiles/templates/code-editor.json`
- `profiles/templates/full-ide.json`
- `profiles/templates/minimal.json`
- `sdk/draft/system.go`
- `sdk/draft/types.go`
- `tests/compat/profiles/runtime-draft0.json`
