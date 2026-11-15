# Spec Delta

## ADDED Requirements

### Requirement: Команда check
`sdd check fast|full` ДОЛЖНА (SHALL) запускать набор по правилам спеки `checks` в
рабочей копии, в которой лежит корень проекта, и записывать прогон. Вывод — по строке на
проверку: имя, итог и длительность, разделённые двумя пробелами; у проверки не `passed` за
строкой идёт хвост её вывода с отступом; последняя строка — итог прогона и короткий SHA
дерева, у `invalid` — оба SHA. Код выхода: 0 при `passed`, 17 (`CHECKS`) при `failed` и
`invalid`, 15 (`PREFLIGHT`), если набор не настроен, корень вне git-репозитория или нет
`git`, 13 при испорченном `sdd.yaml`, 1 при другом имени набора.

#### Scenario: Зелёный набор
- **WHEN** в `checks.fast` две проверки, обе выходят с кодом 0, и запускается `sdd check fast`
- **THEN** две строки с итогом `passed`, итоговая строка `passed` с SHA дерева, код выхода 0

#### Scenario: Красный набор
- **WHEN** одна из проверок `checks.full` выходит с кодом 2
- **THEN** у неё в выводе итог `failed` и хвост её вывода, код выхода 17

#### Scenario: Набор не настроен
- **WHEN** в `sdd.yaml` нет `checks.full` и запускается `sdd check full`
- **THEN** код выхода 15, сообщение называет `checks.full` и `sdd.yaml`, записи нет

#### Scenario: Неизвестный набор
- **WHEN** запускается `sdd check slow`
- **THEN** код выхода 1, справка по использованию выведена в stderr

### Requirement: JSON-вывод прогона
С флагом `--json` команда `check` ДОЛЖНА (SHALL) печатать в stdout ровно один JSON-документ
с полем `"schema": 1`, полем `root` — корнем проекта, `level`, `tree`, `treeAfter` (`null`,
если дерево не менялось), `state` (`passed`, `failed`, `invalid`), `started`, `finished` и
массивом `checks`, где у каждой проверки `name`, `run`, `state` (`passed`, `failed`,
`timeout`, `error`), `exit` (`null`, если процесс не завершился сам), `durationMs` и
`tail`. Схема прогона версионируется независимо от остальных. Диагностика идёт в stderr,
код выхода не зависит от формата вывода.

#### Scenario: Прогон в JSON
- **WHEN** выполняется `sdd check fast --json`, одна проверка падает
- **THEN** stdout разбирается как JSON, `schema` равно 1, `state` — `failed`, у упавшей
  проверки целый `exit` и непустой `tail`, код выхода 17

## MODIFIED Requirements

### Requirement: Фиксированные коды выхода
Бинарь ДОЛЖЕН (SHALL) использовать коды выхода: 0 `OK`, 1 `USAGE` (неизвестная команда,
флаг или неверный аргумент), 10 `NO_ROOT`, 11 `LINT` (есть хотя бы одна находка уровня
`error`), 12 `NOT_FOUND`, 13 `READ_ERROR` (артефакт, файл состояния гейта, `sdd.yaml` или
запись прогона есть, но не читается или испорчен), 14 `IO_ERROR` (сбой окружения: рабочий
каталог недоступен, вывод или запись прогона не пишется или вызов `git` завершился
ошибкой), 15 `PREFLIGHT` (предусловие команды не выполнено, команда ничего не изменила,
причина названа в сообщении: например, нет `git`, шаг уже идёт, worktree разошёлся со
снапшотом, набор проверок не настроен, accept без зелёного `fast` и без причины), 16
`GATE_PENDING` (у change'а есть нерешённый гейт), 17 `CHECKS` (прогон `sdd check` —
`failed` или `invalid`). Готовность `false` или `null` сама по себе не даёт ненулевой код
выхода, и находки `sdd lint` не меняют код выхода других команд; находки гейта и итог
проверок в `status` и `gate` код выхода не меняют.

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

#### Scenario: Испорченный sdd.yaml в status
- **WHEN** в `sdd.yaml` неизвестный ключ, у change'а закрыта вся работа агента, и
  запускается `sdd status`
- **THEN** код выхода 13, сообщение называет `sdd.yaml` и ключ

#### Scenario: Сбой окружения отличается от нечитаемого артефакта
- **WHEN** вывод не может быть записан или рабочий каталог недоступен
- **THEN** код выхода 14, а не 13

#### Scenario: Неизвестный флаг
- **WHEN** запускается `sdd status --bogus`
- **THEN** код выхода 1, справка по использованию выведена в stderr

#### Scenario: Находки гейта не ошибка
- **WHEN** `sdd step finish` поставил гейт с находкой `section-open`
- **THEN** код выхода 0

#### Scenario: Красные проверки в gate show не ошибка
- **WHEN** прогон `fast` на дереве post — `failed`, и выполняется `sdd gate show demo 1`
- **THEN** код выхода 0

### Requirement: Команда version
`sdd version` ДОЛЖНА (SHALL) выводить версию бинаря, а с `--json` — то же в виде
JSON-документа, включая поддерживаемые версии схем: `statusSchema` для вывода `status`,
`lintSchema` для вывода `lint`, `gateSchema` для вывода `gate` и `checkSchema` для вывода
`check`.

#### Scenario: Версия в JSON
- **WHEN** запускается `sdd version --json`
- **THEN** в выводе есть `version`, `statusSchema`, равное 1, `lintSchema`, `gateSchema` и
  `checkSchema`

### Requirement: Команда gate
`sdd gate list [<change>]` ДОЛЖНА (SHALL) выводить последние попытки шагов по одной на
строку: change, шаг, состояние, номер попытки и заголовок раздела, разделённые двумя
пробелами. `sdd gate show <change> <step>` выводит
текущую попытку шага: состояние, вид правки, хеши pre и post, итог наборов `fast` и `full`
на дереве post (пока post нет — без итога), причину accept, если она есть, изменённые
файлы со статусом, находки, комментарии и команду `git diff` для полного diff.
`sdd gate accept`,
`sdd gate refine doc|code|both`, `sdd gate rollback` и `sdd gate comment` принимают
`<change> <step>` и действуют по правилам `step-gate`; `accept` принимает
`--reason <текст>`.

#### Scenario: Список гейтов
- **WHEN** у change'а `demo` шаг `1` принят, а шаг `2` ждёт решения, и выполняется
  `sdd gate list`
- **THEN** выведены две строки: `demo  1  accepted  …` и `demo  2  pending  …`

#### Scenario: Полный diff из вывода
- **WHEN** выполняется `sdd gate show demo 2`
- **THEN** в выводе есть команда `git diff <pre> <post>`, которая выполняется как написано
  и показывает изменения шага

#### Scenario: Итог проверок в show
- **WHEN** в worktree после `step finish` выполнен `sdd check fast`, и выполняется
  `sdd gate show demo 2`
- **THEN** в выводе итог `fast` этого прогона, а итог `full` — «не проверено»

### Requirement: JSON-вывод гейтов
С флагом `--json` команды `gate list` и `gate show` ДОЛЖНЫ (SHALL) печатать ровно один
JSON-документ с полем `"schema": 1`, полем `root` — основным деревом репозитория, где лежит
`.sdd/`, даже при запуске из worktree или из подкаталога проекта, — и массивом `gates`.
Схема гейтов версионируется независимо от схем `status` и `lint`. Каждый элемент содержит
`change`, `step`, `heading`, `attempt`, `state`, `refine` (вид правки — решение `refine`
этой попытки или вход, перенесённый из прошлой попытки, закрытой `refine`: `doc`, `code`,
`both` или `null`), `pre`,
`post` (`null`, пока снапшота нет), `checks` (`null`, пока снапшота нет, иначе объект с
полями `fast` и `full`, каждое — `passed`, `failed`, `invalid` или `unchecked`), `reason`
(причина accept или `null`), `files` (путь и статус), `findings` (`rule`, `file`,
`line`, `message`) и `comments` (`file`, `line`, `text`, `from` — номер попытки, из которой
комментарий перенесён после refine, или `null`). Пустые наборы — пустые массивы.
Поля `checks` и `reason` добавлены без смены номера схемы: прежние поля не менялись.
Диагностика идёт в stderr, код выхода не зависит от формата вывода.

#### Scenario: Гейт в JSON
- **WHEN** выполняется `sdd gate show demo 1 --json` по гейту `pending`
- **THEN** stdout разбирается как JSON, `schema` равно 1, `gates` содержит один элемент с
  `"state": "pending"`, непустыми `pre` и `post` и объектом `checks`

#### Scenario: Гейтов нет
- **WHEN** выполняется `sdd gate list --json` в проекте без шагов
- **THEN** в документе есть `"gates": []` и код выхода 0

#### Scenario: Попытка без post
- **WHEN** выполняется `sdd gate show demo 1 --json` по попытке `running`
- **THEN** у элемента `"post": null` и `"checks": null`