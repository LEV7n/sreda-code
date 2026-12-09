# sreda-code
A lightweight, modular, native code editor with permanent backward compatibility.

## Sreda Code

Лёгкая модульная среда для работы с кодом. Начинаем с Linux и минимального ядра
на Go. Возможности редактора и IDE добавляются модулями. Штатные и сторонние
модули работают через один публичный API.

Реализован экспериментальный процессный runtime без UI: отдельные процессы
модулей и RPC, зависимости, версионированные capabilities и команды, события,
учёт ресурсов, динамические Attach/Detach и очистка после сбоя.
Добавлены XDG persistent paths и безопасная пользовательская JSON-конфигурация
с API собственных путей/настроек модулей. API и SDK находятся в `sdk/draft`
и не объявлены стабильными.

## Принципы

- Linux-first. Другие платформы возможны позже, без усложнения первого ядра.
- Открытое ядро: минимальная инфраструктура для запуска и взаимодействия модулей.
- Все пользовательские возможности реализуются модулями, включая редактор,
  Resource Monitor и Keybindings.
- Подключение и отключение модуля сопровождается учётом и освобождением ресурсов.
- Опубликованные стабильные версионированные контракты сохраняются навсегда.
- Профили установки — манифесты состава, а не разные сборки ядра.

## Документы

- [Конституция](docs/CONSTITUTION.md) — обязательные принципы и порядок решений.
- [Архитектура](docs/ARCHITECTURE.md) — границы ядра, модулей и профилей.
- [Module API: черновик](docs/MODULE_API_DRAFT.md) — контракты и жизненный цикл.
- [Состояние этапа](docs/MINIMAL_CORE_PLAN.md) — выполненное и следующие решения.
- [Процессная модель](docs/DECISION-0001-PROCESS-RUNTIME.md) — принятое техническое решение.
- [Проверки и измерения](docs/VALIDATION.md) — первый этап и его ограничения.
- [Системная конфигурация](docs/CONFIGURATION.md) — XDG, JSON Schema, атомарная запись.
- [Системные контракты](docs/SYSTEM_CONTRACTS.md) — Reconciler, доверие, профили, CLI/TUI/GUI.
- [Решение 0002](docs/DECISION-0002-SYSTEM-CONFIGURATION.md) — устранённые противоречия и границы этапа.
- [Проверка второго этапа](docs/SYSTEM_VALIDATION.md) — результаты новых тестов.
- [AGENTS.md](AGENTS.md) — правила работы для агентов и участников.

## Открытые решения

UI toolkit, формат будущей доставки модулей и окончательная лицензия ещё
не утверждены. Для прототипа выбраны процессы и приватный JSON RPC;
минимальная объявленная версия Go — 1.23.0, первая платформа — Linux.
Существующий [LICENSE](LICENSE) содержит MPL 2.0 и сохранён без изменений.
Наличие этого файла фиксирует текущее состояние репозитория; этот README
не заменяет его текст и не объявляет новое лицензионное решение.

## Сборка и запуск

Нужен Linux и Go 1.23 или новее. Внешних Go-зависимостей нет.

```sh
make build
./bin/sreda -profile profiles/minimal.json -script profiles/demo.cli
```

Или интерактивно: `./bin/sreda -profile profiles/minimal.json`.
Команды CLI, по одной на строку:

```text
attach event-monitor
attach hello
call hello.say draft/0
call event-monitor.poll draft/0
attach resource-monitor
call resource-monitor.snapshot draft/0
detach hello
resources
quit
```

Также доступны `list`, `capability NAME VERSION [JSON]`,
`publish TOPIC VERSION [JSON]`, `detach MODULE`.
На EOF, quit, SIGINT и SIGTERM ядро отключает оставшиеся процессы.
Ответы — JSON lines, ошибки команд дают ненулевой код завершения CLI.
Профиль задаёт состав, команды Attach выбирают момент запуска модулей.

## Конфигурация и системные пути

```sh
./bin/sreda paths
./bin/sreda doctor
./bin/sreda config init
./bin/sreda config validate profiles/minimal.json
```

`config init` явно создаёт отсутствующие файлы в XDG_CONFIG_HOME/sreda-code
(по умолчанию ~/.config/sreda-code), сохраняя существующие. doctor и paths
ничего не записывают. config.json управляет `runtime.timeout_ms`.
Модули получают собственные пути и постоянные настройки через SDK;
Detach эти настройки не удаляет.

`modules.json`, `modules.lock.json` и `repositories.json` уже имеют схемы
и валидацию, но Reconciler/установщик ещё не применяют их автоматически.
Скачивание, export/import, module update/rollback и controller пока спроектированы.
Импорт окружения в будущем потребует отдельного подтверждения новых источников
и разрешений; конфигурация не выдаёт доверие сама себе.

`profiles/minimal.json` — сохранённый тестовый профиль трёх процессов.
Продуктовые Minimal, Code Editor и Full IDE находятся в `profiles/templates/`;
это изменяемые JSON-шаблоны будущих модулей, а не работающие редакторы.
CLI управляет runtime; TUI/GUI пока не реализованы. TUI запланирован раньше GUI,
tcell рассматривается как кандидат, зависимости в ядро не добавлены.

## Проверка

```sh
make check
make test
make race
go test -v ./internal/kernel -run TestRepeatedLifecycleMeasurements -count=1
go test ./internal/kernel -run '^$' -bench BenchmarkLifecycle -benchtime=100x -benchmem
```

В ограниченной среде тестам нужен доступ к локальным Unix socketpair
и запуску дочерних процессов. Go plugin не используется.
Изоляция от падений и зависаний не ограничивает системные права модулей;
запускайте локальные программы, которым доверяете. Подробнее — в архитектуре.

Репозиторий: https://github.com/LEV7n/sreda-code.
