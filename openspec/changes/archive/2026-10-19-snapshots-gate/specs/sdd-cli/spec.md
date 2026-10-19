# Spec Delta

## ADDED Requirements

### Requirement: Команда step
`sdd step start <change> <step>`, `sdd step finish <change> <step>` и
`sdd step abort <change> <step>` ДОЛЖНЫ (SHALL) открывать, завершать и отменять попытку
шага по правилам `step-snapshots` и `step-gate`. `start` печатает путь к worktree, номер
попытки и, если прошлая попытка закрыта refine, вид правки и её комментарии. `finish`
печатает состояние гейта, число изменённых файлов и находки в формате
`file:line: rule — сообщение`. `abort` печатает итоговое состояние попытки. Неизвестное имя
change'а — код 12 и список существующих имён.

#### Scenario: Начало шага
- **WHEN** выполняется `sdd step start demo 1`
- **THEN** в выводе путь `.sdd/wt/demo` и `попытка 1`, код выхода 0

#### Scenario: Завершение шага с находкой
- **WHEN** выполняется `sdd step finish demo 1`, а в разделе осталась открытая задача
- **THEN** в выводе состояние `pending` и строка
  `openspec/changes/demo/tasks.md:<строка>: section-open — …`, код выхода 0

### Requirement: Команда gate
`sdd gate list [<change>]` ДОЛЖНА (SHALL) выводить последние попытки шагов по одной на
строку: change, шаг, состояние, номер попытки и заголовок раздела, разделённые двумя
пробелами. `sdd gate show <change> <step>` выводит
текущую попытку шага: состояние, вид правки, хеши pre и post, изменённые файлы со статусом,
находки, комментарии и команду `git diff` для полного diff. `sdd gate accept`,
`sdd gate refine doc|code|both`, `sdd gate rollback` и `sdd gate comment` принимают
`<change> <step>` и действуют по правилам `step-gate`.

#### Scenario: Список гейтов
- **WHEN** у change'а `demo` шаг `1` принят, а шаг `2` ждёт решения, и выполняется
  `sdd gate list`
- **THEN** выведены две строки: `demo  1  accepted  …` и `demo  2  pending  …`

#### Scenario: Полный diff из вывода
- **WHEN** выполняется `sdd gate show demo 2`
- **THEN** в выводе есть команда `git diff <pre> <post>`, которая выполняется как написано
  и показывает изменения шага

### Requirement: JSON-вывод гейтов
С флагом `--json` команды `gate list` и `gate show` ДОЛЖНЫ (SHALL) печатать ровно один
JSON-документ с полем `"schema": 1`, полем `root` — основным деревом репозитория, где лежит
`.sdd/`, даже при запуске из worktree или из подкаталога проекта, — и массивом `gates`.
Схема гейтов версионируется независимо от схем `status` и `lint`. Каждый элемент содержит
`change`, `step`, `heading`, `attempt`, `state`, `refine` (вид правки — решение `refine`
этой попытки или вход, перенесённый из прошлой попытки, закрытой `refine`: `doc`, `code`,
`both` или `null`), `pre`,
`post` (`null`, пока снапшота нет), `files` (путь и статус), `findings` (`rule`, `file`,
`line`, `message`) и `comments` (`file`, `line`, `text`, `from` — номер попытки, из которой
комментарий перенесён после refine, или `null`). Пустые наборы — пустые массивы.
Диагностика идёт в stderr, код выхода не зависит от формата вывода.

#### Scenario: Гейт в JSON
- **WHEN** выполняется `sdd gate show demo 1 --json` по гейту `pending`
- **THEN** stdout разбирается как JSON, `schema` равно 1, `gates` содержит один элемент с
  `"state": "pending"` и непустыми `pre` и `post`

#### Scenario: Гейтов нет
- **WHEN** выполняется `sdd gate list --json` в проекте без шагов
- **THEN** в документе есть `"gates": []` и код выхода 0

## MODIFIED Requirements

### Requirement: Фиксированные коды выхода
Бинарь ДОЛЖЕН (SHALL) использовать коды выхода: 0 `OK`, 1 `USAGE` (неизвестная команда,
флаг или неверный аргумент), 10 `NO_ROOT`, 11 `LINT` (есть хотя бы одна находка уровня
`error`), 12 `NOT_FOUND`, 13 `READ_ERROR` (артефакт или файл состояния гейта есть, но не
читается или испорчен), 14 `IO_ERROR` (сбой окружения: рабочий каталог недоступен, вывод
не пишется или вызов `git` завершился ошибкой), 15 `PREFLIGHT` (предусловие команды не
выполнено, команда ничего не изменила, причина названа в сообщении: например, нет `git`,
шаг уже идёт, worktree разошёлся со снапшотом), 16
`GATE_PENDING` (у change'а есть нерешённый гейт). Готовность `false` или `null` сама по
себе не даёт ненулевой код выхода, и находки `sdd lint` не меняют код выхода других
команд; находки гейта код выхода не меняют.

#### Scenario: Неготовый change — не ошибка
- **WHEN** `sdd status <change>` сообщает готовность `false`
- **THEN** код выхода 0

#### Scenario: Сломанная форма — ошибка
- **WHEN** `sdd lint` нашёл находку уровня `error`
- **THEN** код выхода 11

#### Scenario: Сломанная форма не ломает status
- **WHEN** у change'а есть находки `sdd lint` уровня `error`, но его артефакты читаются, и
  запускается `sdd status`
- **THEN** код выхода 0, а готовность вычисляется по правилам вердикта и от находок не
  зависит: `impl-numbering` не мешает готовности `true`

#### Scenario: Нечитаемый артефакт в status
- **WHEN** артефакт change'а есть, но не читается, и запускается `sdd status`
- **THEN** код выхода 13, а причина названа на языке проекта

#### Scenario: Сбой окружения отличается от нечитаемого артефакта
- **WHEN** вывод не может быть записан или рабочий каталог недоступен
- **THEN** код выхода 14, а не 13

#### Scenario: Неизвестный флаг
- **WHEN** запускается `sdd status --bogus`
- **THEN** код выхода 1, справка по использованию выведена в stderr

#### Scenario: Находки гейта не ошибка
- **WHEN** `sdd step finish` поставил гейт с находкой `section-open`
- **THEN** код выхода 0

### Requirement: Команда version
`sdd version` ДОЛЖНА (SHALL) выводить версию бинаря, а с `--json` — то же в виде
JSON-документа, включая поддерживаемые версии схем: `statusSchema` для вывода `status`,
`lintSchema` для вывода `lint` и `gateSchema` для вывода `gate`.

#### Scenario: Версия в JSON
- **WHEN** запускается `sdd version --json`
- **THEN** в выводе есть `version`, `statusSchema`, равное 1, `lintSchema` и `gateSchema`