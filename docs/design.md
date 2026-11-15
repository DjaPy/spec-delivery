# workflow-sdd — дизайн

Open-source инструмент spec-driven разработки для нескольких CLI-агентов. Синтез двух
прообразов:

- **FDD** (VK, плагин Claude Code над OpenSpec) — дисциплина постановки: уровни фичи и
  цепочки, закрытый словарь разделов `tasks.md`, готовность `true/false/null`, guard-хуки,
  клейм через `origin`, `report.md`.
- **SpecBuddy** (IntelliJ-плагин) — контроль результата: гейт после шага
  (Accept / Refine doc|code|both / Rollback), снапшоты pre/post, worktree на единицу работы,
  промпты с отрицательным периметром.

Исходные исследования: `fdd-plagin-issledovanie.md`, `specbuddy-plagin-issledovanie.md`.
Дизайн согласован в brainstorm-сессии 2026-09-19.

---

## 1. Решения

| Тема | Решение |
| --- | --- |
| Где контроль | Оба конца: проработка без развилок (FDD) + гейт после шага (SpecBuddy) |
| Агенты | Claude Code, Codex, pi, oh-my-pi — первого класса, включая автономный режим |
| Уровни | Фича → change → цепочка |
| Топология | Спеки и код в одном репозитории |
| Ядро | Обязательный Go-бинарь `sdd` (Go 1.27.3); скиллы тонкие, правила — в коде |
| Библиотеки | `github.com/DjaPy/gokit-services` — стандарт проекта для сервисной обвязки: `core/entrypoint` + `core/service` (жизненный цикл `sdd serve`), `workerpool` (параллельные цепочки, три ревьюера), `periodic` (`sdd watch`). Эти пакеты зависят только от stdlib. Тесты — `testify`, как в библиотеке. Тяжёлые пакеты (`kafka`, `dbservice`, `redisservice`, `grpc`, `http`, `healthserver`) не используем |
| OpenSpec | Обёртка над `opsx:*`; формат `openspec/` не меняем |
| Язык | Машиночитаемые токены — EN; проза и содержимое — на языке пользователя |
| Оркестрация | Бинарь дирижирует: сам запускает агента на исполнение. Скиллы — только для проработки (диалог) |
| Снапшоты | Worktree на change + скрытые refs `refs/sdd/<change>/<step>/<попытка>/{pre,post}`: refine и rollback не стирают снапшоты прошлых попыток |
| Accept change | Ветка готова; вливает человек. Скиллы и `sdd` в интерактивном режиме не коммитят |
| Цепочки | Локально — параллельные worktree; при общем `origin` — клейм содержательным коммитом |
| Ревью | Три фокуса; исполнитель каждого настраивается (в т.ч. другой агент/модель) |
| Проверки | Линтеры/типы/тесты запускает бинарь, не агент; `fast` после шага, `full` для готовности |
| IDE | Панель + нативный гейт; JetBrains и VS Code в первом релизе; тонкие клиенты над `sdd serve` |
| Установка | `sdd init --agents …` раскладывает всё; скиллы вшиты в бинарь |
| Аудитория | Публичный проект, двойное лицензирование: AGPL-3.0-or-later плюс коммерческая лицензия для закрытых интеграций и SaaS. Телеметрии нет. Figma — вне ядра |
| CLI | `charm.land/fang/v2` (поверх `cobra`) для команд, справки и ошибок; `lipgloss/v2` для вывода; `bubbletea/v2` — под будущий интерактивный режим |

---

## 2. Компоненты

```
sdd (Go, один бинарь)
├── core/      модель: Feature, Change, Section{kind}, Chain, Link, Step
│              парсеры: реестр фичи, tasks.md, chain.md, report.md
│              резолвер: состояние, готовность (true/false/null), groomed
├── lint/      форма артефактов
├── vcs/       worktree, скрытые refs, синтетический снапшот (write-tree/commit-tree),
│              rollback, claim через origin
├── agents/    адаптеры claude | codex | pi | omp:
│                Launch(prompt, mode, model)  — флаги, resume, prompt-файл
│                GuardShim(mode)              — --settings / -c hooks / -e ext.ts
│                OpsxInvoke(op, change)       — как вызвать opsx:* у этого агента
├── guard/     `sdd guard --run|--interactive`: tool-call JSON на stdin → allow|deny|ask
├── checks/    запуск checks.fast / checks.full, результаты в .sdd/runs
├── gate/      pending-гейты, комментарии, accept | refine{doc,code,both} | rollback
├── runner/    step, apply, chain run, resume; preflight
├── review/    три фокуса × настраиваемый исполнитель
├── prompts/   шаблоны промптов (embed)
├── serve/     JSON-RPC по stdio для IDE-клиентов, `watch`
└── install/   `sdd init`: вшитые скиллы, guard-адаптеры, `openspec init`
```

**Инвариант:** решение принимается по артефактам, а не по ответу агента. После каждого
запуска бинарь сам перечитывает `tasks.md`, diff и результаты проверок.

### Guard по агентам (проверено 2026-09-19)

| Агент | Механизм на время запуска |
| --- | --- |
| Claude Code | `claude --settings <file>` с `PreToolUse` → `sdd guard` |
| Codex | `-c features.hooks=true -c hooks.PreToolUse=[…]` |
| pi 0.84 | `-e <ext.ts>`, событие `tool_call` → `{ block: true, reason }` |
| omp 18.2 | `-e <ext.ts>` / `--hook=<file>` (форк pi, тот же API) |

Логика guard одна — в Go; адаптер только пробрасывает событие в `sdd guard`.

---

## 3. Артефакты

```
openspec/                               как есть
openspec/changes/<change>/report.md     append-only, шапка «это отчёт, не задание»
features/<feature>/
  context.md                            зачем, для кого, решения уровня фичи
  tasks.md                              реестр подзадач
  chains/<chain>.md                     звенья, переходы, Claim, Block, Log
sdd.yaml                                конфиг проекта (без путей машины)
.sdd/                                   локальное состояние, игнорирует сам себя: wt/, gates/, runs/
~/.config/sdd/                          настройки машины
```

Строка реестра: `- [ ] <change> - <intent> deps: <changes|none> · @<owner|unassigned>`.

### Словарь разделов `tasks.md` change'а

| Заголовок | kind | Исполнитель | В готовности | Шаг гейта |
| --- | --- | --- | --- | --- |
| `## N. <free name>` | impl | агент | да | да — раздел = шаг |
| `## Review` | review | агент | да | да |
| `## Acceptance fixes` | fixes | агент | да | да |
| `## Acceptance` | acceptance | человек | нет | — |
| `## Open questions` | questions | человек решает | нет | — |
| `## Manual` | manual | человек делает | нет | — |

- Готовность = `impl` + `review` + `fixes` закрыты **и** `checks.full` зелёный на текущем
  дереве. Незнакомый раздел с открытыми пунктами, пустой `tasks.md` или устаревшие
  проверки → `null` с указанием причины.
- `## Acceptance fixes` при создании получает последний пункт «Re-run review on fixes».
- Содержимое fenced-блоков при разборе игнорируется.
- Отпечаток тела раздела хранится в `.sdd/` — видно правку после выполнения.
- Машиночитаемые поля — закрытые наборы, пояснение только **после** токена:
  `Mode: autonomous|interactive`, `Claim: free|active|done`, `Block: none (…)`,
  вердикт звена `ready|not-ready`.

---

## 4. Проверки

```yaml
checks:
  fast:            # после каждого шага, до гейта
    - { name: lint,  run: "golangci-lint run ./..." }
    - { name: unit,  run: "go test ./... -short" }
  full:            # готовность change, вердикт звена
    - { name: test,  run: "go test ./...", timeout: 15m }
```

- Сейчас набор запускают вручную через `sdd check fast|full`; `step finish` до вехи 5
  не запускает `fast`. Последний результат хранится в основном дереве в
  `.sdd/runs/checks/<дерево>/<набор>.yaml` (команда, код, хвост вывода, SHA дерева).
  Файлы фаз будущего runner'а `.sdd/runs/<id>.yaml` лежат отдельно.
- В вехе 5 бинарь будет запускать `fast` в worktree после выхода агента.
- Красный `fast` → один круг починки агентом в рамках шага → гейт с фактическим статусом.
- Accept на красном — только с причиной, она пишется в `report.md` как отклонение.
- `sdd init` предлагает команды по стеку (Makefile, go.mod, package.json, pyproject).

---

## 5. Потоки

**Шаг** (`sdd step <change> <N>`):
preflight → worktree `.sdd/wt/<change>` (ветка `change/<slug>`) → pre-снапшот →
агент («только раздел N, не трогай остальное, остановись», guard interactive) →
post-снапшот → `checks.fast` (+1 круг починки) → проверка артефактов (чекбоксы раздела
закрыты, diff непуст, вне раздела ничего не отмечено) → pending-гейт.

Гейт: accept → запись в `report.md`; refine doc|code|both (вход — комментарии и вывод
проверок) → новый прогон от pre; rollback → созданное шагом удаляется, изменённое восстанавливается из pre, чекбоксы
раздела сняты.
Закрытые чекбоксы при пустом diff — ошибка, не гейт.

**Change** (`sdd apply <change>`): шаги подряд с гейтом после каждого → `## Review` →
`checks.full`.

**Цепочка** (`sdd chain run <chain>`): preflight (все звенья groomed, `Mode: autonomous`,
нет `Open questions`, стыки описаны, guard `--run` отвечает allow, в settings нет ask/deny
на git) → claim → worktree цепочки от `Base` из файла → по звеньям: apply без гейтов →
review → `checks.full` → вердикт по артефактам → ready: коммит звена, запись в Log,
`report.md` предыдущих передаётся следующему; иначе `Block` и стоп. Гейты звеньев
создаются после прогона, по одному на звено; rollback звена откатывает его и последующие.

---

## 6. IDE

- `sdd serve --stdio` — JSON-RPC (по образцу LSP). Методы = команды CLI; уведомления
  `state/changed`, `run/progress`, `gate/pending`. Сетевого порта нет.
- Гейт — состояние на диске (`.sdd/gates/<change>/<step>/gate.yaml`), а не блокирующий процесс:
  переживает закрытие IDE; проходится из IDE, CLI или revdiff/plannotator.
- Комментарии — `.sdd/gates/<change>/<step>/comments.yaml`: записи `attempt`, `from`,
  `file`, `line`, `text`, которые все клиенты показывают строкой `file:line: text`.
- Панель: фича → change → разделы по kind с раздельными счётчиками агент/человек;
  цепочки с клеймом и блокировкой; pending-гейты подсвечены.
- Клиенты JetBrains (Kotlin) и VS Code (TS) без логики.

---

## 7. Ошибки

- Невыводимое → `null` с причиной; runner не стартует.
- Неизвестность в git (ошибка `ls-remote`, не читается `origin/<chain>:<file>`) → клейм не
  ставим, на локальную копию не откатываемся.
- Таймаут агента → post-снапшот того, что есть, шаг `interrupted`, гейт с пометкой.
- Обрыв `sdd` → фаза прогона в `.sdd/runs/<id>.yaml`, `sdd resume`.
- Фиксированные коды выхода: `NO_ROOT`, `LINT`, `PREFLIGHT`, `CLAIM_LOST`,
  `CHAIN_BLOCKED`, `GATE_PENDING`, …

## 8. Тестирование

- Юнит: парсеры, готовность, словарь, git-разбор guard; регрессии из FDD.
- Git-фикстуры во временных репо: снапшоты, rollback, worktree, клейм через bare-origin.
- `sdd-fake-agent` — скриптуемый агент для сквозных тестов runner/цепочек/гейтов без LLM.
- Контракт адаптеров: guard-shim каждого агента на образцовых tool-call JSON.
- Форматы из вшитых скиллов парсятся ядром.
- Golden-тесты протокола `serve`; IDE-клиенты — против записанных сессий.
- Живые агенты — ночной e2e, вне обязательного CI.

---

## 9. Вехи (OpenSpec changes)

| # | Change | Содержание | Зависит от |
| --- | --- | --- | --- |
| 1 | `core-model` | Go-модуль, CLI-скелет, модель, парсеры, резолвер, `sdd status --json`, коды выхода | — |
| 2 | `lint` | `sdd lint` | 1 |
| 3 | `snapshots-gate` | worktree, refs, rollback, гейты на диске, комментарии | 1 |
| 4 | `checks` | `checks.fast/full`, `.sdd/runs`, готовность с проверками | 1, 3 |
| 5 | `agent-adapters-guard` | 4 адаптера, `sdd guard`, промпты, `sdd step/apply`, fake-agent | 3, 4 |
| 6 | `review` | три фокуса, настраиваемые исполнители | 5 |
| 7 | `feature-level` | реестр фичи, скиллы проработки, `report.md` | 1, 5 |
| 8 | `chains` | цепочки, claim, `chain run`, resume | 5, 6, 7 |
| 9 | `serve-protocol` | `sdd serve --stdio`, `watch` | 3, 4 |
| 10 | `ide-jetbrains` | панель + гейт | 9 |
| 11 | `ide-vscode` | панель + гейт | 9 |
| 12 | `install` | `sdd init`, дистрибуция (brew, releases) | 5, 7 |
