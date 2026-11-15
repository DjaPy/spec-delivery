# workflow-sdd — архитектура (C4)

Диаграммы в нотации C4 на Mermaid. Первая часть — то, что есть в коде сейчас (вехи
`core-model`, `lint`, `snapshots-gate` и `checks`), вторая — целевая архитектура из
[design.md](design.md).

На целевых диаграммах серым показано то, чего ещё нет; в описании элемента указана веха,
которая его вводит (номера из раздела 9 `design.md`).

## Сейчас

### Контекст

`sdd` читает артефакты, которые создаёт OpenSpec, и отвечает, в каком они состоянии.
Шаг change'а проходит в отдельном worktree: `sdd` снимает снапшоты до и после работы и
ставит гейт, решение по которому принимает человек. Агентов он пока не запускает: работу
шага делает человек или агент, вызванный вручную. `sdd` не коммитит — ветку change'а
вливает человек.

```mermaid
C4Context
  title Контекст — сейчас

  Person(dev, "Разработчик", "Ведёт change'и через OpenSpec, проходит гейты")
  System_Ext(agent, "CLI-агент", "Claude Code, Codex, pi, omp")

  System(sdd, "sdd", "Go-бинарь: status, lint, check, step, gate, version")

  System_Ext(openspec, "OpenSpec CLI", "Создаёт и валидирует артефакты")
  SystemDb_Ext(repo, "Репозиторий", "openspec/changes/*: proposal.md, tasks.md, specs")
  System_Ext(git, "Git", "worktree change'а, скрытые refs/sdd/*")
  System_Ext(ci, "GitHub Actions", "make test lint lint-specs check-dependencies vuln")

  Rel(dev, sdd, "status, lint, step, gate", "CLI")
  Rel(agent, sdd, "status --json, lint --json", "CLI")
  Rel(dev, openspec, "opsx:*")
  Rel(openspec, repo, "пишет артефакты")
  Rel(sdd, repo, "читает; report.md — в worktree")
  Rel(sdd, git, "worktree, снапшоты, откат", "git как процесс")
  Rel(ci, sdd, "sdd lint --strict")

  UpdateLayoutConfig($c4ShapeInRow="3", $c4BoundaryInRow="1")
```

Уровень контейнеров сейчас вырожденный: один бинарь, файлы `openspec/` и локальный
`.sdd/`, поэтому сразу компоненты.

### Компоненты `sdd`

Markdown разбирает только `mdscan`; `tasksmd` и `change` строятся поверх него, а `lint`
и находки гейта видят ровно то же, что и резолвер готовности. `git` запускает только
`vcs`.

```mermaid
C4Component
  title Компоненты sdd — сейчас

  Person(user, "Человек, агент или скрипт")

  Container_Boundary(bin, "sdd — Go 1.27.3, один бинарь") {
    Component(main, "cmd/sdd", "fang", "Точка входа, коды выхода")
    Component(cli, "internal/cli", "cobra", "status, lint, check, step, gate, version; выбор корня и change'ей")
    Component(cliout, "internal/cliout", "lipgloss", "Текст и JSON со schema, очистка управляющих символов")
    Component(lint, "internal/lint", "Go", "Таблица правил формы артефактов")
    Component(checks, "internal/checks", "Go", "Конфиг, запуск fast и full, итог по дереву")
    Component(gate, "internal/gate", "Go, YAML", "Попытки шага, гейт, решения, комментарии, report.md")
    Component(vcs, "internal/vcs", "git", "Worktree change'а, снапшоты в refs/sdd/*, откат к pre")
    Component(change, "internal/change", "Go", "Состояние change'а, режим из ## Mode")
    Component(tasksmd, "internal/tasksmd", "Go", "Разделы и задачи tasks.md")
    Component(mdscan, "internal/mdscan", "Go", "Единственный построчный разбор markdown")
    Component(model, "internal/model", "Go", "Словарь разделов, счётчики, вердикт готовности")
    Component(project, "internal/project", "Go", "Корень, список change'ей, безопасное чтение")
  }

  ContainerDb(fs, "openspec/changes", "Markdown", "proposal.md, tasks.md")
  ContainerDb(state, ".sdd/", "YAML, игнорирует сам себя", "wt/, gates/, runs/checks/<дерево>/<набор>.yaml")
  System_Ext(git, "git")

  Rel(user, main, "sdd …")
  Rel(main, cli, "NewRoot")
  Rel(cli, project, "FindRoot, ChangeNames")
  Rel(cli, change, "Load")
  Rel(cli, lint, "Check")
  Rel(cli, checks, "Load, Execute")
  Rel(checks, vcs, "Tree")
  Rel(gate, checks, "записи и итоги прогонов")
  Rel(cli, gate, "Open, ParseRefine, Start, Finish, Abort, Decide, Comment, List, Show")
  Rel(cli, cliout, "Status, Lint, Gate*, *JSON")
  Rel(cli, vcs, "типы ошибок → коды выхода")
  Rel(cli, model, "Change")
  Rel(cliout, gate, "View, Attempt, State")
  Rel(cliout, lint, "Finding")
  Rel(cliout, model, "Change, Counts, Verdict")
  Rel(gate, vcs, "Open, At, Dir, ChangeWorktree, ChangeBase, Worktree, Snapshot, Untracked, SaveUntracked, LoadUntracked, HiddenRules, Diverged, HeadMoved, Changes, Restore, Refs, HasFile, ReadBlob, Tracked, CheckRefName, MainTree, Prefix, ValidHash, Branch, BranchRef")
  Rel(gate, tasksmd, "Parse, ClearMarks, ParseCheckbox")
  Rel(gate, mdscan, "Walk")
  Rel(gate, model, "ClassifyHeading, Section")
  Rel(gate, project, "ReadFile, ArtifactPath")
  Rel(gate, change, "TasksFile, ReportFile")
  Rel(gate, state, "gate.yaml, comments.yaml, flock")
  Rel(vcs, git, "временный индекс, commit-tree")
  Rel(lint, change, "ParseMode")
  Rel(lint, tasksmd, "Parse, ParseCheckbox")
  Rel(lint, mdscan, "Walk")
  Rel(lint, model, "Kind, Section, Mode")
  Rel(lint, project, "ReadFile, ArtifactPath, ReadError")
  Rel(change, tasksmd, "Parse")
  Rel(change, project, "ReadFile, ArtifactPath")
  Rel(change, mdscan, "Walk")
  Rel(tasksmd, mdscan, "Walk")
  Rel(tasksmd, model, "Section")
  Rel(change, model, "Ready")
  Rel(project, fs, "os.Root, чтение")

  UpdateLayoutConfig($c4ShapeInRow="3", $c4BoundaryInRow="1")
```

## Цель

### Контекст

Бинарь дирижирует: сам запускает агента на шаг, держит его под guard, снимает снапшоты,
запускает проверки и ставит гейт. Решение принимается по артефактам, а не по ответу
агента.

```mermaid
C4Context
  title Контекст — цель

  Person(dev, "Разработчик", "Прорабатывает фичу, проходит гейты, вливает ветку")

  System_Boundary(wsdd, "workflow-sdd") {
    System(sdd, "sdd", "Источник правды о состоянии; шаги, гейты, проверки, цепочки")
  }

  System_Ext(ide, "IDE", "JetBrains, VS Code")
  System_Ext(agent, "CLI-агенты", "Claude Code, Codex, pi, omp")
  System_Ext(openspec, "OpenSpec", "opsx:*, формат openspec/")
  System_Ext(git, "Git", "Worktree, скрытые refs, origin для клейма")
  System_Ext(tools, "Инструменты проверок", "Линтеры, типы, тесты из sdd.yaml")
  System_Ext(revdiff, "revdiff / plannotator", "Запасной гейт")

  Rel(dev, ide, "Панель, Accept / Refine / Rollback")
  Rel(dev, agent, "Проработка через скиллы")
  Rel(dev, sdd, "CLI")
  Rel(ide, sdd, "JSON-RPC", "sdd serve --stdio")
  Rel(sdd, agent, "Headless-запуск шага", "Launch + guard shim")
  Rel(agent, sdd, "Каждый tool call", "sdd guard")
  Rel(agent, openspec, "opsx:*")
  Rel(sdd, git, "Снапшоты, rollback, claim")
  Rel(sdd, tools, "checks.fast, checks.full")
  Rel(revdiff, sdd, "Комментарии гейта")

  UpdateElementStyle(ide, $bgColor="#9e9e9e", $borderColor="#757575")
  UpdateElementStyle(revdiff, $bgColor="#9e9e9e", $borderColor="#757575")
  UpdateElementStyle(tools, $bgColor="#9e9e9e", $borderColor="#757575")
  UpdateLayoutConfig($c4ShapeInRow="3", $c4BoundaryInRow="1")
```

### Контейнеры

IDE-клиенты и guard-адаптеры не содержат логики: всё, что они делают, — вызов `sdd`.
Гейт — состояние на диске, а не ждущий процесс, поэтому его можно пройти из IDE, CLI или
revdiff.

```mermaid
C4Container
  title Контейнеры — цель

  Person(dev, "Разработчик")
  System_Ext(agent, "CLI-агент", "Claude Code, Codex, pi, omp")
  System_Ext(openspec, "OpenSpec CLI", "opsx:*")
  System_Ext(git, "Git / origin", "worktree, refs/sdd/*")

  System_Boundary(wsdd, "workflow-sdd") {
    Container(sdd, "sdd", "Go 1.27.3", "Есть: status, lint, step, gate. План: apply, chain, guard, serve, init")
    Container(jb, "Плагин JetBrains", "Kotlin", "Панель и нативный гейт; веха 10")
    Container(vsc, "Расширение VS Code", "TypeScript", "Панель и нативный гейт; веха 11")
    Container(skills, "Скиллы проработки", "Markdown, вшиты в бинарь", "Диалог grooming; вехи 7, 12")
    Container(shim, "Guard-адаптеры", "settings, hooks, ext.ts", "Пробрасывают tool call в sdd guard; веха 5")
    ContainerDb(artifacts, "Артефакты", "Markdown в репозитории", "openspec/changes есть; features/, chains/, report.md — вехи 7, 8")
    ContainerDb(cfg, "sdd.yaml", "YAML", "checks.fast, checks.full, исполнители ревью; вехи 4, 6")
    ContainerDb(state, ".sdd/", "Локально, игнорирует сам себя", "wt/, gates/ есть; runs/ — веха 4")
  }

  Rel(dev, jb, "Панель, гейт")
  Rel(dev, vsc, "Панель, гейт")
  Rel(dev, sdd, "CLI")
  Rel(jb, sdd, "JSON-RPC", "stdio")
  Rel(vsc, sdd, "JSON-RPC", "stdio")
  Rel(sdd, agent, "Запуск шага", "headless")
  Rel(agent, skills, "Загружает")
  Rel(agent, shim, "PreToolUse / tool_call")
  Rel(shim, sdd, "allow | deny | ask", "sdd guard")
  Rel(agent, openspec, "opsx:*")
  Rel(sdd, artifacts, "Читает; пишет report.md, Claim, Log")
  Rel(sdd, cfg, "Читает")
  Rel(sdd, state, "Гейты, прогоны, worktree")
  Rel(sdd, git, "Снапшоты, rollback, claim")

  UpdateElementStyle(jb, $bgColor="#9e9e9e", $borderColor="#757575")
  UpdateElementStyle(vsc, $bgColor="#9e9e9e", $borderColor="#757575")
  UpdateElementStyle(skills, $bgColor="#9e9e9e", $borderColor="#757575")
  UpdateElementStyle(shim, $bgColor="#9e9e9e", $borderColor="#757575")
  UpdateElementStyle(cfg, $bgColor="#9e9e9e", $borderColor="#757575")
  UpdateLayoutConfig($c4ShapeInRow="4", $c4BoundaryInRow="1")
```

### Компоненты `sdd`

Нынешние пакеты `model`, `mdscan`, `tasksmd`, `change` и `project` здесь собраны в один
блок `core`; вехи 7 и 8 добавят в него разбор реестра фичи, `chain.md` и `report.md`.

```mermaid
C4Component
  title Компоненты sdd — цель

  Container(ide, "IDE-клиенты", "Kotlin, TypeScript")
  Person(user, "Разработчик")
  System_Ext(agent, "CLI-агенты", "claude, codex, pi, omp")
  System_Ext(git, "Git")

  Container_Boundary(bin, "sdd") {
    Component(cli, "cli, cliout", "cobra, fang, lipgloss", "Команды, вывод, коды выхода")
    Component(serve, "serve", "JSON-RPC по stdio", "Методы = команды CLI, watch; веха 9")
    Component(install, "install", "embed", "sdd init: скиллы, guard-адаптеры, openspec init; веха 12")
    Component(lint, "lint", "Go", "Форма артефактов")

    Component(runner, "runner", "Go", "step, apply, chain run, resume, preflight; вехи 5, 8")
    Component(review, "review", "workerpool", "Три фокуса, исполнитель настраивается; веха 6")
    Component(gate, "gate", "Go", "Pending-гейты, комментарии, accept, refine, rollback")
    Component(guard, "guard", "Go", "tool call на stdin → allow, deny, ask; веха 5")

    Component(core, "core", "Go", "Модель, парсеры, резолвер готовности true/false/null")
    Component(agents, "agents", "Go", "Адаптеры: Launch, GuardShim, OpsxInvoke; веха 5")
    Component(prompts, "prompts", "embed", "Шаблоны промптов с отрицательным периметром; веха 5")
    Component(checks, "checks", "Go", "checks.fast, checks.full → .sdd/runs; веха 4")
    Component(vcs, "vcs", "git", "Worktree, скрытые refs, снапшоты, rollback; claim — веха 8")
  }

  Rel(user, cli, "sdd …")
  Rel(ide, serve, "JSON-RPC")
  Rel(agent, guard, "Каждый tool call")

  Rel(cli, lint, "")
  Rel(cli, runner, "")
  Rel(cli, gate, "")
  Rel(serve, runner, "")
  Rel(serve, gate, "")
  Rel(serve, core, "Состояние")
  Rel(install, prompts, "Вшитые скиллы")

  Rel(lint, core, "Тот же разбор")
  Rel(runner, core, "Готовность, проверка артефактов")
  Rel(runner, agents, "Запуск шага")
  Rel(runner, prompts, "Промпт шага")
  Rel(runner, checks, "fast после шага, full для готовности")
  Rel(runner, vcs, "pre / post снапшоты")
  Rel(runner, review, "## Review")
  Rel(runner, gate, "Ставит гейт")
  Rel(review, agents, "Ревьюеры")
  Rel(gate, vcs, "Rollback post → pre")
  Rel(gate, core, "report.md, чекбоксы раздела")
  Rel(guard, core, "Режим, границы шага")
  Rel(agents, agent, "Headless-запуск")
  Rel(vcs, git, "")

  UpdateElementStyle(serve, $bgColor="#9e9e9e", $borderColor="#757575")
  UpdateElementStyle(install, $bgColor="#9e9e9e", $borderColor="#757575")
  UpdateElementStyle(runner, $bgColor="#9e9e9e", $borderColor="#757575")
  UpdateElementStyle(review, $bgColor="#9e9e9e", $borderColor="#757575")
  UpdateElementStyle(guard, $bgColor="#9e9e9e", $borderColor="#757575")
  UpdateElementStyle(agents, $bgColor="#9e9e9e", $borderColor="#757575")
  UpdateElementStyle(prompts, $bgColor="#9e9e9e", $borderColor="#757575")
  UpdateElementStyle(checks, $bgColor="#9e9e9e", $borderColor="#757575")
  UpdateElementStyle(ide, $bgColor="#9e9e9e", $borderColor="#757575")
  UpdateLayoutConfig($c4ShapeInRow="4", $c4BoundaryInRow="1")
```

### Вехи

Не C4, но показывает, в каком порядке серое станет цветным.

```mermaid
flowchart LR
  m1["1 core-model"]:::done
  m2["2 lint"]:::done
  m3["3 snapshots-gate"]:::done
  m4["4 checks"]
  m5["5 agent-adapters-guard"]
  m6["6 review"]
  m7["7 feature-level"]
  m8["8 chains"]
  m9["9 serve-protocol"]
  m10["10 ide-jetbrains"]
  m11["11 ide-vscode"]
  m12["12 install"]

  m1 --> m2
  m1 --> m3
  m1 --> m4
  m3 --> m4
  m3 --> m5
  m4 --> m5
  m5 --> m6
  m1 --> m7
  m5 --> m7
  m5 --> m8
  m6 --> m8
  m7 --> m8
  m3 --> m9
  m4 --> m9
  m9 --> m10
  m9 --> m11
  m5 --> m12
  m7 --> m12

  classDef done fill:#2e7d32,stroke:#1b5e20,color:#fff
```
