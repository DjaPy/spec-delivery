# Вывод CLI для выбранного проекта

## MODIFIED Requirements

### Requirement: Команда step
`sdd step start <change> <step>`, `sdd step finish <change> <step>` и `sdd step abort <change> <step>` ДОЛЖНЫ (SHALL) открывать, завершать и отменять попытку шага по правилам `step-snapshots` и `step-gate` в области выбранного проекта. `start` печатает фактический путь к worktree, номер попытки и, если прошлая попытка закрыта refine, вид правки и её комментарии. `finish` печатает состояние гейта, число изменённых файлов и находки в формате `file:line: rule — сообщение`. `abort` печатает итоговое состояние попытки. Неизвестное имя change'а — код 12 и список существующих имён выбранного проекта.

#### Scenario: Начало шага
- **WHEN** выполняется `sdd step start demo 1`
- **THEN** в выводе фактический путь к worktree `demo` в области текущего проекта и `попытка 1`, код выхода 0

#### Scenario: Завершение шага с находкой
- **WHEN** выполняется `sdd step finish demo 1`, а в разделе осталась открытая задача
- **THEN** в выводе состояние `pending` и строка `openspec/changes/demo/tasks.md:<строка>: section-open — …`, код выхода 0 для проекта в корне репозитория
