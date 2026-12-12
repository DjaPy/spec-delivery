window.__ModuleLoader__.load({
  id: '@workflow-sdd/dsh-panel',
  factory(require) {
    const React = require('react');
    const h = React.createElement;
    const id = '@workflow-sdd/dsh-panel';
    const kind = 'workflow-sdd';
    const slot = 'sidebar.right.pane.tab';
    const namespace = 'workflow-sdd-panel';
    const service = 'workflowSddPanel';
    const record = value => value !== null && typeof value === 'object' && !Array.isArray(value);
    const text = (value, limit) => typeof value === 'string' && value.length > 0 && value.length <= limit;
    const inputText = value => text(value, 512) && !value.includes('\0');
    const positive = value => Number.isSafeInteger(value) && value > 0;
    const hash = value => typeof value === 'string' && /^[a-f0-9]{40}(?:[a-f0-9]{24})?$/.test(value);
    const uuid = value => typeof value === 'string' && /^(?:[a-f0-9]{8}-[a-f0-9]{4}-[1-8][a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}|0{8}-0{4}-0{4}-0{4}-0{12}|f{8}-f{4}-f{4}-f{4}-f{12})$/i.test(value);
    const json = value => value === null || ['string', 'boolean'].includes(typeof value)
      || Number.isFinite(value) || (Array.isArray(value) ? value.every(json) : record(value) && Object.values(value).every(json));
    const fieldsOf = (value, required, optional = {}) => record(value)
      && Object.entries(required).every(([key, check]) => Object.hasOwn(value, key) && check(value[key]))
      && Object.keys(value).every(key => Object.hasOwn(required, key) || Object.hasOwn(optional, key)
        && (value[key] === undefined || optional[key](value[key])));
    const isString = value => typeof value === 'string';
    const isAgent = value => ['codex', 'pi', 'omp'].includes(value);
    const isRefinement = value => ['doc', 'code', 'both'].includes(value);
    const runInput = value => fieldsOf(value, { change: inputText, agent: isAgent },
      { step: inputText, model: inputText, timeout: value => text(value, 64) });
    const gateFields = { change: inputText, step: inputText, attempt: positive, post: hash };
    const decisionInput = value => {
      const action = candidate => candidate === value.action;
      switch (value?.action) {
        case 'accept': return fieldsOf(value, { ...gateFields, action }, { reason: inputText });
        case 'refine': return fieldsOf(value, { ...gateFields, action, kind: isRefinement });
        case 'rollback': return fieldsOf(value, { ...gateFields, action });
        case 'comment': return fieldsOf(value, { ...gateFields, action, file: inputText, line: positive,
          text: value => isString(value) && value.length <= 4096 });
        default: return false;
      }
    };
    const records = (value, check = record) => Array.isArray(value) && value.every(check);
    const named = value => record(value) && isString(value.name) && value.name.length > 0;
    const changesShape = doc => records(doc.changes, change => named(change)
      && (change.sections === undefined || records(change.sections)));
    const featuresShape = doc => records(doc.features, feature => named(feature) && records(feature.rows)
      && (feature.issues == null || records(feature.issues)));
    const artifactShape = (doc, root, shape) => doc === null || (record(doc) && doc.schema === 1 && doc.root === root && shape(doc) && json(doc));
    const overviewShape = value => fieldsOf(value, { root: isString, gitRoot: value => value === null || isString(value), generation: uuid,
      writable: value => typeof value === 'boolean', changes: doc => artifactShape(doc, value.root, changesShape),
      features: doc => artifactShape(doc, value.root, featuresShape), gates: json, runs: json,
      issues: value => Array.isArray(value) && value.every(issue => fieldsOf(issue,
        { part: isString, code: isString, message: isString })) });
    const strict = (typeSymbol, check = json) => {
      const parse = value => {
        if (!check(value)) throw new TypeError(`Неверное значение ${typeSymbol}`);
        return value;
      };
      return { mode: 'strict', typeSymbol, create: () => ({ parse, safeParse(value) {
        try { return { success: true, data: parse(value) }; }
        catch (error) { return { success: false, error }; }
      } }) };
    };
    const sessionCodec = strict('@deepseek-ai/dsh-session/types#SessionId', value => text(value, 256));
    const identity = { name: 'agent', wire: 'agentId', source: 'lookup', lookup: 'agent', codec: sessionCodec, strictCodec: sessionCodec };
    const parameter = (name, codec) => ({ name, wire: name, source: 'json', codec, strictCodec: codec });
    const descriptor = (method, parameters = [], mode) => ({
      id: `${id}#${service}/${method}`, namespace: service, service, method, invocation: { kind: 'direct' }, mode,
      parameters: [identity, ...parameters], cancellation: { parameter: 'signal' },
      result: parameters.length ? strict(`${id}#Detail`) : strict(`${id}#Overview`, overviewShape),
    });
    const read = (method, ...fields) => descriptor(method, fields.map(name => parameter(name, strict('string', value => text(value, 512)))));
    const write = (method, type, check) => descriptor(method, [parameter('generation', strict('string', uuid)),
      parameter('input', strict(`${id}#${type}`, check))]);
    const contribution = { package: id, descriptors: [
      descriptor('overview'), descriptor('watch', [], 'stream'), read('readChange', 'change'),
      read('readGate', 'change', 'step'), read('readRun', 'id'),
      write('run', 'RunInput', runInput), write('decide', 'DecisionInput', decisionInput),
    ] };
    const dictionaries = {
      en: {
        moduleTitle: 'Spec-driven development',
        description: 'Plan changes, run steps, and review their results.', loading: 'Connecting to SDD…', reading: 'Reading saved state…',
        unavailable: 'The SDD connection is not available.', stale: 'Disconnected: these results may be out of date.',
        reconnecting: 'Reconnecting to SDD…',
        features: 'Features', changes: 'Active changes', gates: 'Gates', runs: 'Saved runs', sections: 'Sections and steps',
        empty: 'No entries', unknown: 'Unknown', pending: 'Not ready', ready: 'Ready', done: 'Marked complete in registry',
        open: 'Not marked complete in registry', dependencies: 'Dependencies', accepted: 'Accepted steps', source: 'Source',
        incomplete: 'The overview is incomplete.', reconnect: 'Reconnect', project: 'Project', back: 'Back', navigation: 'Spec-driven development navigation',
        groomed: 'Groomed', notGroomed: 'Needs grooming', grooming: 'Grooming', readiness: 'Readiness',
        context: 'Feature brief', registry: 'Change registry', planned: 'Planned', active: 'Active', archived: 'Archived',
        ambiguous: 'Ambiguous source', missingReport: 'No acceptance report', unknownReport: 'Acceptance report unavailable',
        noLongerListed: 'This item is no longer available in the overview.', readonly: 'Read-only session. Running and decisions are disabled.',
        chains: 'Saved chain runs', chainsNote: 'Only saved runs are listed here. Use the CLI to view plans or manage chain links.',
        runsIncomplete: 'The list of saved runs is incomplete.', links: 'Chain links', current: 'Current link',
        agentWork: 'Agent tasks', humanWork: 'Human tasks', total: 'Total', completed: 'Done', remaining: 'Open',
        mode: 'Mode', step: 'Step', gate: 'Gate', state: 'State', phase: 'Phase', attempt: 'Attempt',
        files: 'Changed files', checks: 'Checks', findings: 'Findings', comments: 'Comments', pre: 'Before (pre)', post: 'Shown version (post)',
        reason: 'Reason', optionalReason: 'Reason (optional)', refineKind: 'Scope of refinement', doc: 'Documentation', code: 'Code', both: 'Both',
        file: 'File path', line: 'Line', commentText: 'Comment text', from: 'From attempt',
        accept: 'Accept', refine: 'Request refinement', rollback: 'Roll back', comment: 'Add comment', cancel: 'Close form',
        confirm: 'Confirm', rollbackNote: 'This restores the pre-step snapshot for the shown attempt.',
        reviewVersion: 'Review the new gate version before opening another decision form.',
        gateChanged: 'The gate has changed. This form cannot act on the new version.',
        conflict: 'Gate conflict: nothing was resent. Review the current version and confirm again.',
        noDecision: 'Decisions require a pending gate with a post snapshot.', saved: 'Gate updated.',
        executor: 'Executor', apply: 'Apply next action', runStep: 'Run step',
        running: 'Request in progress. You can still browse saved state.', runCompleted: 'Saved run result',
        busy: 'SDD is busy. Nothing was resent.', unconfirmed: 'The outcome was not confirmed. Check saved runs and gates before acting again.',
        started: 'Started', finished: 'Finished', model: 'Model', fixes: 'Fixes', output: 'Saved output tail', outcomeCode: 'SDD code',
        invalidForm: 'Check the fields before confirming.', pendingGate: 'Open current gate',
        runFailed: 'The executor failed.', runFailedPending: 'The executor failed; its changes await a decision.',
        runPending: 'The changes await a decision.', unreadable: 'Could not read this record.', reread: 'Read again',
        overviewTitle: 'Project overview', change: 'Change', feature: 'Feature', run: 'Run',
        awaiting: 'Awaiting decision', decisions: 'Gate decision', noFeatures: 'No features in this project.',
        noChanges: 'No active changes.', noRuns: 'No saved runs yet.', noGates: 'No gates yet.',
        changeKind: 'Section type', diagnostics: 'Details', checked: 'Marked in registry', unchecked: 'Not marked in registry',
        marksDone: 'All marked', marksPartial: 'Partly marked', marksOpen: 'No marks', marksNone: 'No tasks', marksOf: 'of',
        gateAccepted: 'Accepted', gateRefined: 'Needs refinement', gateRolledBack: 'Rolled back', dateLocale: 'en',
        gateRunning: 'In progress', gateAborted: 'Aborted',
        runStepKind: 'Step run', runChainKind: 'Chain run', chooseDecision: 'Choose an action for the version shown above.',
        diffNote: 'Only file paths are shown here. Compare the pre and post snapshots in Git to review the changes.',
        gateNotListed: 'This attempt is not yet visible in the gate list.', filesNone: 'No changed files.',
        details: 'Details', allRuns: 'All runs', latestRun: 'Latest attempt', recentStepRuns: 'Recent step runs',
        noRecentStepRuns: 'No dated step runs are available.', openRun: 'Open run',
        pipeline: 'Pipeline', implementation: 'Implementation', reviewStage: 'Review', fixesStage: 'Acceptance fixes',
        fullChecks: 'Full checks', phaseTitle: 'Run phases', phaseStart: 'Preparation', phaseAgent: 'Executor',
        phaseFast: 'Fast checks', phaseFix: 'Repair', phaseFinish: 'Handoff', phaseFull: 'Full checks',
        phaseDone: 'Completed', phaseCurrent: 'In progress', phaseFuture: 'Not started', phaseUnknown: 'Not confirmed',
        phaseFailed: 'Failed', checksPassed: 'Passed', checksMissing: 'No result', checksStale: 'Out of date',
        checksInvalid: 'Invalid result', indexedTasks: 'Tasks marked',
        runRunning: 'Running', runDone: 'Completed', runInterrupted: 'Interrupted', runBlocked: 'Blocked',
        runStopped: 'Saved cursor at stop', linkSaved: 'Result saved', linkCursor: 'Saved cursor', handoff: 'Handoff',
        phaseRecheck: 'Repeat checks', phaseRecorded: 'Outcome saved', chainClaim: 'Reservation', chainPublish: 'Publication',
        chainStopped: 'Stopped', runError: 'Run failed', chainCommit: 'Saved commit', latestAvailable: 'Latest available attempt',
        runUnavailable: 'A link to the gate for this exact result is not available.', historyPartial: 'Only dated, readable runs are shown.',
        gateVersionReplaced: 'This shortcut points to a different gate version. Review the current version before deciding.',
        openCurrentVersion: 'Open current version', launchPending: 'Resolve the pending gate before running.',
        launchRunning: 'A step in this change is already running.', gateQueueUnknown: 'Pending gates could not be read.',
        resultNotes: 'Findings and comments', moreFiles: 'More changed files', checksTimeout: 'Timed out', checksError: 'Check error',
      },
      ru: {
        moduleTitle: 'Разработка по спецификациям',
        description: 'Планируйте изменения, запускайте шаги и принимайте результаты.', loading: 'Подключение к SDD…', reading: 'Читаем сохранённое состояние…',
        unavailable: 'Подключение к SDD недоступно.', stale: 'Связь потеряна: показанные данные могли устареть.',
        reconnecting: 'Восстанавливаем подключение к SDD…',
        features: 'Продуктовые задачи', changes: 'Активные изменения', gates: 'Гейты', runs: 'Сохранённые прогоны', sections: 'Разделы и шаги',
        empty: 'Нет записей', unknown: 'Неизвестно', pending: 'Не готово', ready: 'Готово', done: 'Отмечено в реестре',
        open: 'Не отмечено в реестре', dependencies: 'Зависимости', accepted: 'Принятые шаги', source: 'Источник',
        incomplete: 'Обзор неполный.', reconnect: 'Подключиться заново', project: 'Проект', back: 'Назад', navigation: 'Разделы модуля',
        groomed: 'Проработано', notGroomed: 'Нужна проработка', grooming: 'Проработанность', readiness: 'Готовность',
        context: 'Постановка', registry: 'Реестр изменений', planned: 'Запланировано', active: 'Активно', archived: 'В архиве',
        ambiguous: 'Неоднозначный источник', missingReport: 'Отчёт о приёмке отсутствует', unknownReport: 'Отчёт о приёмке недоступен',
        noLongerListed: 'Эта запись больше не доступна в обзоре.', readonly: 'Сессия доступна только для чтения. Запуск и решения отключены.',
        chains: 'Сохранённые прогоны цепочек', chainsNote: 'Здесь только сохранённые прогоны. Планы и управление звеньями доступны в CLI.',
        runsIncomplete: 'Список сохранённых прогонов неполный.', links: 'Звенья цепочки', current: 'Текущее звено',
        agentWork: 'Задачи агента', humanWork: 'Задачи человека', total: 'Всего', completed: 'Закрыто', remaining: 'Открыто',
        mode: 'Режим', step: 'Шаг', gate: 'Гейт', state: 'Состояние', phase: 'Фаза', attempt: 'Попытка',
        files: 'Изменённые файлы', checks: 'Проверки', findings: 'Находки', comments: 'Комментарии', pre: 'Исходный снимок (pre)', post: 'Показанная версия (post)',
        reason: 'Причина', optionalReason: 'Причина (необязательно)', refineKind: 'Объём доработки', doc: 'Документация', code: 'Код', both: 'Документация и код',
        file: 'Путь файла', line: 'Строка', commentText: 'Текст комментария', from: 'Из попытки',
        accept: 'Принять', refine: 'На доработку', rollback: 'Откатить', comment: 'Добавить комментарий', cancel: 'Закрыть форму',
        confirm: 'Подтвердить', rollbackNote: 'Для показанной попытки будет восстановлен исходный снимок шага.',
        reviewVersion: 'Посмотрите новую версию гейта, затем откройте новую форму.',
        gateChanged: 'Гейт изменился. Эта форма не может действовать по новой версии.',
        conflict: 'Конфликт гейта: запрос не повторялся. Посмотрите текущую версию и подтвердите решение заново.',
        noDecision: 'Решение доступно только для гейта, который ждёт приёмки и имеет снимок post.', saved: 'Гейт обновлён.',
        executor: 'Исполнитель', apply: 'Выполнить следующее действие', runStep: 'Запустить шаг',
        running: 'Запрос выполняется. Сохранённое состояние можно просматривать.', runCompleted: 'Сохранённый итог прогона',
        busy: 'SDD занят. Запрос не повторялся.', unconfirmed: 'Итог не подтверждён. Перед новым действием проверьте сохранённые прогоны и гейты.',
        started: 'Начало', finished: 'Окончание', model: 'Модель', fixes: 'Исправления', output: 'Конец сохранённого вывода', outcomeCode: 'Код SDD',
        invalidForm: 'Проверьте поля перед подтверждением.', pendingGate: 'Открыть текущий гейт',
        runFailed: 'Исполнитель завершился с ошибкой.', runFailedPending: 'Исполнитель завершился с ошибкой; оставленные правки ждут решения.',
        runPending: 'Правки ждут решения.', unreadable: 'Не удалось прочитать запись.', reread: 'Перечитать',
        overviewTitle: 'Обзор проекта', change: 'Изменение', feature: 'Продуктовая задача', run: 'Прогон',
        awaiting: 'Ждёт решения', decisions: 'Решение по гейту', noFeatures: 'В этом проекте нет продуктовых задач.',
        noChanges: 'Нет активных изменений.', noRuns: 'Сохранённых прогонов пока нет.', noGates: 'Гейтов пока нет.',
        changeKind: 'Тип раздела', diagnostics: 'Подробности', checked: 'Отмечено в реестре', unchecked: 'Не отмечено в реестре',
        marksDone: 'Все пункты отмечены', marksPartial: 'Часть отмечена', marksOpen: 'Без отметок', marksNone: 'Нет пунктов', marksOf: 'из',
        gateAccepted: 'Принято', gateRefined: 'На доработке', gateRolledBack: 'Откачено', dateLocale: 'ru',
        gateRunning: 'Выполняется', gateAborted: 'Прервано',
        runStepKind: 'Прогон шага', runChainKind: 'Прогон цепочки', chooseDecision: 'Выберите действие для показанной версии.',
        diffNote: 'Здесь только список файлов. Чтобы увидеть правки, сравните снимки pre и post в Git.',
        gateNotListed: 'Эта попытка пока не отображается в списке гейтов.', filesNone: 'Нет изменённых файлов.',
        details: 'Детали', allRuns: 'Все прогоны', latestRun: 'Последняя попытка', recentStepRuns: 'Последние прогоны шагов',
        noRecentStepRuns: 'Нет доступных прогонов шагов с датой запуска.', openRun: 'Открыть прогон',
        pipeline: 'Пайплайн', implementation: 'Реализация', reviewStage: 'Ревью', fixesStage: 'Исправления по приёмке',
        fullChecks: 'Полные проверки', phaseTitle: 'Фазы прогона', phaseStart: 'Подготовка', phaseAgent: 'Работа исполнителя',
        phaseFast: 'Быстрые проверки', phaseFix: 'Исправление', phaseFinish: 'Передача на приёмку', phaseFull: 'Полные проверки',
        phaseDone: 'Завершено', phaseCurrent: 'Выполняется', phaseFuture: 'Ещё не началось', phaseUnknown: 'Не подтверждено',
        phaseFailed: 'Не пройдено', checksPassed: 'Пройдены', checksMissing: 'Результата нет', checksStale: 'Результат устарел',
        checksInvalid: 'Результат недействителен', indexedTasks: 'Отмечено в задачах',
        runRunning: 'Выполняется', runDone: 'Прогон завершён', runInterrupted: 'Прерван', runBlocked: 'Заблокировано',
        runStopped: 'Курсор на момент остановки', linkSaved: 'Результат сохранён', linkCursor: 'Сохранённый курсор', handoff: 'Передача результата',
        phaseRecheck: 'Повторные проверки', phaseRecorded: 'Итог сохранён', chainClaim: 'Резервирование', chainPublish: 'Публикация',
        chainStopped: 'Остановка', runError: 'Ошибка прогона', chainCommit: 'Сохранённый коммит', latestAvailable: 'Последняя доступная попытка',
        runUnavailable: 'Нет ссылки на гейт для этой версии результата.', historyPartial: 'Показаны только доступные прогоны с датой запуска.',
        gateVersionReplaced: 'Эта ссылка ведёт к другой версии гейта. Перед решением откройте и проверьте текущую версию.',
        openCurrentVersion: 'Открыть текущую версию', launchPending: 'Перед запуском нужно решить ожидающий гейт.',
        launchRunning: 'Один из шагов этого изменения уже выполняется.', gateQueueUnknown: 'Не удалось прочитать ожидающие гейты.',
        resultNotes: 'Находки и комментарии', moreFiles: 'Другие изменённые файлы', checksTimeout: 'Время истекло', checksError: 'Ошибка проверки',
      },
    };
    const css = `
      .workflow-sdd {
        --sdd-surface: var(--dsw-alias-bg-layer-1); --sdd-inset: var(--dsw-alias-bg-layer-2);
        --sdd-line: var(--dsw-alias-border-l1); --sdd-muted: var(--dsw-alias-label-secondary);
        --sdd-accent: var(--dsw-alias-brand-primary);
        box-sizing: border-box; min-width: 0; min-height: 0; height: 100%; overflow: auto;
        color: var(--dsw-alias-label-primary); font-size: 13px; line-height: 1.45; overflow-wrap: anywhere;
      }
      .workflow-sdd .sdd-frame { max-width: 48rem; margin-inline: auto; padding: 16px 14px 24px; }
      .workflow-sdd :is(h1, h2, h3, p, pre, ul, ol, dl, dd) { margin: 0; }
      .workflow-sdd :is(h1, h2, h3, strong) { font-weight: 650; }
      .workflow-sdd h1 { font-size: 20px; line-height: 1.25; letter-spacing: -.018em; }
      .workflow-sdd h2 { font-size: 13px; line-height: 1.35; }
      .workflow-sdd .sdd-stack { display: grid; gap: 14px; min-width: 0; }
      .workflow-sdd .sdd-project, .workflow-sdd .sdd-page, .workflow-sdd .sdd-block { display: grid; gap: 7px; min-width: 0; }
      .workflow-sdd .sdd-project { grid-template-columns: auto minmax(0, 1fr); align-items: start; gap: 9px; }
      .workflow-sdd .sdd-project-body { display: grid; gap: 2px; min-width: 0; }
      .workflow-sdd .sdd-project-body .sdd-type { font-weight: 700; }
      .workflow-sdd details.sdd-project-path { padding: 0; border: 0; background: transparent; }
      .workflow-sdd .sdd-project-path > summary { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
      .workflow-sdd .sdd-project-path[open] > summary { margin-bottom: 3px; }
      .workflow-sdd .sdd-type, .workflow-sdd .sdd-muted { color: var(--sdd-muted); font-size: 12px; }
      .workflow-sdd .sdd-page { gap: 4px; padding: 11px 0 0; border-top: 1px solid var(--sdd-line); }
      .workflow-sdd .sdd-block-title, .workflow-sdd .sdd-controls { display: flex; gap: 6px; flex-wrap: wrap; align-items: center; }
      .workflow-sdd .sdd-block-title { justify-content: space-between; }
      .workflow-sdd .sdd-icon { display: inline-grid; place-items: center; width: 26px; height: 26px; border-radius: 7px;
        color: var(--sdd-accent); background: var(--sdd-inset); flex: none; }
      .workflow-sdd .sdd-project > .sdd-icon { width: 32px; height: 32px; }
      .workflow-sdd svg { display: block; flex: none; }
      .workflow-sdd :is(.sdd-list, .sdd-card, .sdd-empty, details, fieldset, .sdd-notice, .sdd-metric) {
        min-width: 0; box-sizing: border-box; border: 1px solid var(--sdd-line); border-radius: 9px; background: var(--sdd-surface);
      }
      .workflow-sdd :is(.sdd-card, .sdd-notice, .sdd-empty) { padding: 10px; }
      .workflow-sdd .sdd-card { display: grid; gap: 8px; }
      .workflow-sdd .sdd-list { list-style: none; padding: 0; }
      .workflow-sdd .sdd-list > li { min-width: 0; }
      .workflow-sdd .sdd-list > li + li { border-top: 1px solid var(--sdd-line); }
      .workflow-sdd .sdd-row, .workflow-sdd button.sdd-row {
        display: flex; align-items: center; gap: 8px; width: 100%; min-width: 0; box-sizing: border-box;
        padding: 8px 9px; text-align: start; border: 0; border-radius: 0; background: transparent;
      }
      .workflow-sdd li:first-child > .sdd-row { border-start-start-radius: 8px; border-start-end-radius: 8px; }
      .workflow-sdd li:last-child > .sdd-row { border-end-start-radius: 8px; border-end-end-radius: 8px; }
      .workflow-sdd .sdd-row-copy { flex: 1; min-width: 0; display: grid; gap: 3px; }
      .workflow-sdd .sdd-row-copy-marked { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; }
      .workflow-sdd .sdd-row-title { display: grid; gap: 2px; flex: 1 0 auto; min-width: 0; max-width: 100%; }
      .workflow-sdd .sdd-chevron { color: var(--sdd-muted); }
      .workflow-sdd .sdd-empty { border-style: dashed; color: var(--sdd-muted); font-size: 12px; }
      .workflow-sdd .sdd-badge { display: inline-flex; align-items: baseline; min-width: 0; max-width: 100%; box-sizing: border-box;
        padding: 2px 7px; border-radius: 999px; background: var(--sdd-inset); color: var(--dsw-alias-label-primary); font-size: 11px; font-weight: 600; }
      .workflow-sdd .sdd-badge > span { min-width: 0; }
      .workflow-sdd .sdd-count { min-width: 1em; justify-content: center; font-variant-numeric: tabular-nums; }
      .workflow-sdd [data-tone=warn] { --sdd-tone: var(--dsw-alias-state-warn-primary); }
      .workflow-sdd [data-tone=good] { --sdd-tone: var(--dsw-alias-state-success-primary); }
      .workflow-sdd [data-tone=bad] { --sdd-tone: var(--dsw-alias-state-error-primary); }
      .workflow-sdd .sdd-badge[data-tone]::before { content: ''; flex: none; align-self: center; margin-inline-end: 5px;
        width: 6px; height: 6px; border-radius: 50%; background: var(--sdd-tone); }
      .workflow-sdd :is(.sdd-check-mark, .sdd-mark-label) { box-sizing: border-box;
        background: var(--sdd-inset); border: 1px solid var(--dsw-alias-border-l2); }
      .workflow-sdd .sdd-check-mark { display: inline-grid; place-items: center; flex: none; width: 18px; height: 18px;
        border-radius: 5px; color: var(--sdd-tone, var(--sdd-muted)); }
      .workflow-sdd .sdd-mark-label { padding: 2px 7px; border-radius: 999px; max-width: 100%; min-width: 0;
        font-size: 11px; font-variant-numeric: tabular-nums; color: var(--sdd-muted); }
      .workflow-sdd :is(.sdd-check-mark, .sdd-mark-label)[data-tone] {
        border-color: color-mix(in srgb, var(--sdd-tone) 52%, var(--dsw-alias-border-l2));
        background: color-mix(in srgb, var(--sdd-tone) 13%, var(--sdd-inset)); }
      .workflow-sdd .sdd-mark-label[data-tone] { color: var(--dsw-alias-label-primary); }
      .workflow-sdd .sdd-notice, .workflow-sdd .sdd-emphasis { border-inline-start: 3px solid var(--sdd-tone, var(--sdd-accent)); }
      .workflow-sdd .sdd-info { display: grid; gap: 2px; }
      .workflow-sdd .sdd-info dt { color: var(--sdd-muted); font-size: 12px; }
      .workflow-sdd .sdd-meta { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 112px), 1fr)); gap: 8px 12px; }
      .workflow-sdd .sdd-metric { display: grid; gap: 4px; padding: 9px 10px; }
      .workflow-sdd .sdd-metric strong { font-size: 18px; font-variant-numeric: tabular-nums; }
      .workflow-sdd .sdd-step-work { display: grid; gap: 10px; }
      .workflow-sdd .sdd-step-work .sdd-step-progress { border: 0; padding: 0; }
      .workflow-sdd .sdd-step-work > form { border-top: 1px solid var(--sdd-line); padding-top: 8px; }
      .workflow-sdd .sdd-step-work fieldset.sdd-step-launch { border: 0; padding: 0; }
      .workflow-sdd .sdd-row-detail { margin: 0 9px 8px; padding: 4px 8px; }
      .workflow-sdd .sdd-graph { list-style: none; display: grid; padding: 0; }
      .workflow-sdd .sdd-graph > li { position: relative; display: grid; padding: 3px 0 6px 28px; min-width: 0; }
      .workflow-sdd .sdd-graph > li:not(:last-child)::before { content: ''; position: absolute;
        inset-inline-start: 8px; top: 15px; bottom: -15px;
        border-inline-start: 1px solid color-mix(in srgb, var(--sdd-muted) 45%, var(--sdd-line)); }
      .workflow-sdd .sdd-graph-node { position: absolute; inset-inline-start: 0; inset-block-start: 8px;
        display: grid; place-items: center; width: 17px; height: 17px; box-sizing: border-box;
        border: 1px solid currentColor; border-radius: 50%; color: var(--sdd-tone, var(--sdd-muted)); background: var(--sdd-surface); }
      .workflow-sdd .sdd-graph-node[data-tone=live] { --sdd-tone: var(--sdd-accent); }
      .workflow-sdd .sdd-graph-row { display: flex; align-items: center; flex-wrap: wrap; gap: 4px 8px; min-height: 27px; }
      .workflow-sdd .sdd-graph-row > strong { flex: 1 1 8em; }
      .workflow-sdd .sdd-graph-row[aria-current=step] { background: var(--sdd-inset); border-radius: 5px; }
      .workflow-sdd .sdd-step-latest { background: var(--sdd-inset); }
      .workflow-sdd .sdd-gate-actions { padding: 10px; border: 1px solid var(--sdd-line); border-radius: 9px; }
      .workflow-sdd .sdd-gate-actions .sdd-danger { margin-inline-start: auto; }
      .workflow-sdd .sdd-step-progress { gap: 5px; align-content: center; }
      .workflow-sdd .sdd-step-progress .sdd-controls { justify-content: space-between; }
      .workflow-sdd .sdd-step-progress strong { font-variant-numeric: tabular-nums; }
      .workflow-sdd .sdd-step-progress progress { appearance: none; width: 100%; height: 4px; border: 0;
        border-radius: 999px; background: var(--sdd-inset); color: var(--sdd-accent); }
      .workflow-sdd .sdd-step-progress progress::-webkit-progress-bar { background: var(--sdd-inset); border-radius: 999px; }
      .workflow-sdd .sdd-step-progress progress::-webkit-progress-value { background: var(--sdd-accent); border-radius: 999px; }
      .workflow-sdd .sdd-step-progress progress::-moz-progress-bar { background: var(--sdd-accent); border-radius: 999px; }
      .workflow-sdd .sdd-step-work form { min-width: 0; }
      .workflow-sdd fieldset.sdd-step-launch { display: grid; align-content: center; height: 100%; padding: 10px; }
      .workflow-sdd .sdd-step-launch :is(select, button) { min-height: 32px; }
      .workflow-sdd .sdd-step-empty { gap: 6px 10px; padding: 7px 0; border-bottom: 1px solid var(--sdd-line); }
      .workflow-sdd .sdd-step-results { display: grid; gap: 8px; }
      .workflow-sdd .sdd-sr-only { position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px;
        overflow: hidden; clip-path: inset(50%); white-space: nowrap; border: 0; }
      .workflow-sdd :is(code, pre) { font-size: .93em; }
      .workflow-sdd pre { padding: 8px; border-radius: 6px; background: var(--sdd-inset); white-space: pre-wrap; overflow-wrap: anywhere; }
      .workflow-sdd details { padding: 8px 10px; }
      .workflow-sdd details[open] > summary { margin-bottom: 8px; }
      .workflow-sdd summary { cursor: pointer; font-weight: 600; }
      .workflow-sdd fieldset { padding: 8px 10px 10px; margin: 0; }
      .workflow-sdd legend { padding-inline: 4px; font-weight: 650; }
      .workflow-sdd .sdd-field { display: grid; gap: 4px; min-width: 0; }
      .workflow-sdd .sdd-run-controls { align-items: end; }
      .workflow-sdd .sdd-run-controls .sdd-field { flex: 1 1 95px; }
      .workflow-sdd .sdd-step-launch .sdd-field { flex: 0 1 106px; }
      .workflow-sdd :is(button, select, input, textarea) { box-sizing: border-box; min-width: 0; max-width: 100%; min-height: 30px;
        font: inherit; color: inherit; text-align: start; background: var(--sdd-surface);
        border: 1px solid var(--dsw-alias-border-l2); border-radius: 7px; padding: 4px 8px; }
      .workflow-sdd :is(select, input, textarea) { color-scheme: inherit; width: 100%; }
      .workflow-sdd textarea { resize: vertical; }
      .workflow-sdd button { white-space: normal; overflow-wrap: anywhere; }
      .workflow-sdd button.sdd-primary { font-weight: 650; border-color: var(--sdd-accent); background: var(--sdd-inset); }
      .workflow-sdd button.sdd-danger { border-color: var(--dsw-alias-state-error-primary); }
      .workflow-sdd button.sdd-quiet { border-color: transparent; background: transparent; }
      .workflow-sdd button:enabled { cursor: pointer; }
      .workflow-sdd button:enabled:hover { background: var(--sdd-inset); }
      .workflow-sdd button.sdd-primary:enabled:hover { background: color-mix(in srgb, var(--sdd-accent) 12%, var(--sdd-inset)); }
      .workflow-sdd :disabled { opacity: .6; }
      .workflow-sdd :is(button, select, input, textarea, summary, h1, legend):focus-visible { outline: 2px solid var(--sdd-accent); outline-offset: 2px; }
      .workflow-sdd .sdd-row:focus-visible { outline-offset: -3px; }
      .workflow-sdd .sdd-nav { flex-wrap: nowrap; min-width: 0; gap: 4px; font-size: 12px; }
      .workflow-sdd .sdd-nav > button { min-height: 28px; padding: 3px 5px; color: var(--sdd-muted);
        overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
      .workflow-sdd .sdd-nav > button:first-child { flex: none; }
    `;
    const icons = {
      project: 'M5 6h14M5 12h14M5 18h14M8 4v4m8 2v4m-5 2v4',
      feature: 'M3 7h7l2 2h9v10H3z',
      change: 'M6 3h8l4 4v14H6zM14 3v5h4M9 12h6m-6 4h6',
      check: 'm5 12 4 4L19 6',
      partial: 'M6 12h12',
      gate: 'M12 3 3 12l9 9 9-9zM12 8v4m0 4h.01',
      run: 'M4 12h4l3-6 4 12 2-6h3',
      next: 'm10 6 6 6-6 6',
    };
    const icon = (name, size = 16) => h('svg', { 'aria-hidden': true, width: size, height: size, viewBox: '0 0 24 24',
      fill: 'none', stroke: 'currentColor', strokeWidth: 1.65, strokeLinecap: 'round', strokeLinejoin: 'round' }, h('path', { d: icons[name] }));
    const mark = name => h('span', { className: 'sdd-icon' }, icon(name));
    const chevron = () => h('span', { className: 'sdd-chevron' }, icon('next', 14));
    const rows = value => Array.isArray(value) ? value : [];
    const emptyState = message => h('p', { className: 'sdd-empty' }, message);
    const list = (items, empty, item, tag = 'ul') => items.length
      ? h(tag, { role: 'list', className: 'sdd-list' }, items.map(item)) : empty && emptyState(empty);
    const button = (label, onClick, props) => h('button', { type: 'button', onClick, ...props }, label);
    const rowLink = (name, label, onClick, extra, marker) => {
      const title = h('strong', null, label);
      const tone = marker?.state === 'done' ? 'good' : marker?.state === 'partial' ? 'warn' : undefined;
      const leading = marker ? h('span', { className: 'sdd-check-mark', 'aria-hidden': true, 'data-tone': tone },
        tone && icon(tone === 'good' ? 'check' : 'partial', 14)) : mark(name);
      const copy = marker ? h('span', { className: 'sdd-row-copy sdd-row-copy-marked' },
        h('span', { className: 'sdd-row-title' }, title, extra),
        h('span', { className: 'sdd-mark-label', 'data-tone': tone }, marker.label))
        : h('span', { className: 'sdd-row-copy' }, title, extra);
      const content = [leading, copy, onClick && chevron()];
      return onClick ? h('button', { type: 'button', className: 'sdd-row', onClick }, ...content) : h('div', { className: 'sdd-row' }, ...content);
    };
    const badge = (label, tone) => h('span', { className: 'sdd-badge', 'data-tone': tone }, h('span', null, label));
    const chips = (...items) => h('span', { className: 'sdd-controls' }, ...items);
    const status = (message, alert = false, tone = alert ? 'bad' : undefined) => h('p', {
      className: 'sdd-notice', role: alert ? 'alert' : 'status', 'data-tone': tone,
    }, message);
    const block = (label, count, ...children) => h('section', { className: 'sdd-block' },
      h('div', { className: 'sdd-block-title' }, h('h2', null, label), count != null && h('span', { className: 'sdd-badge sdd-count' }, count)), ...children);
    const card = (...children) => h('div', { className: 'sdd-card' }, ...children);
    const muted = value => h('span', { className: 'sdd-muted' }, value);
    const info = (label, value) => h('dl', { className: 'sdd-info' }, h('dt', null, label), h('dd', null, value));
    const meta = (...children) => h('div', { className: 'sdd-meta' }, ...children);
    const disclosure = (label, ...children) => h('details', null, h('summary', null, label), h('div', { className: 'sdd-block' }, ...children));
    const field = (label, control) => h('label', { className: 'sdd-field' }, muted(label), control);
    const diagnostic = error => [error?.code, error?.details?.sddCode, error?.message].filter(value => value != null).join(' · ');
    function connectionFeedback({ data, error, reconnecting }, canConnect, t) {
      const timedOut = error?.code === 'sdd-panel/initialize-timeout' && error.message;
      const heading = data ? t('stale') : timedOut || t(error || !canConnect ? 'unavailable' : 'loading');
      const detail = error ? (timedOut ? (data ? error.message : '') : diagnostic(error))
        : data && reconnecting && canConnect ? t('reconnecting') : '';
      return { message: [heading, detail].filter(Boolean).join(' '), retryLabel: error ? t('reconnect') : null };
    }
    const truthBadge = (value, yes, no, t) => badge(t(value === true ? yes : value === false ? no : 'unknown'),
      value === true ? 'good' : value === false ? 'warn' : undefined);
    const truth = (value, why, label, yes, no, t) => info(t(label), h('div', { className: 'sdd-info' },
      chips(truthBadge(value, yes, no, t)), why && muted(why)));
    const stepId = section => section.kind === 'impl' && positive(section.number) ? String(section.number)
      : ['review', 'fixes'].includes(section.kind) ? section.kind : null;
    function sectionMarker({ done, open, total }, t) {
      if (![done, open, total].every(value => Number.isSafeInteger(value) && value >= 0) || done + open !== total) {
        return { state: 'unknown', label: t('unknown') };
      }
      const [state, key] = total === 0 ? ['none', 'marksNone'] : done === total ? ['done', 'marksDone']
        : done > 0 ? ['partial', 'marksPartial'] : ['open', 'marksOpen'];
      return { state, label: total ? `${t(key)} · ${done} ${t('marksOf')} ${total}` : t(key) };
    }
    const place = (file, line) => positive(line) ? `${file}:${line}` : file;
    const sourceLabel = (source, t) => ['planned', 'active', 'archived', 'ambiguous'].includes(source) ? t(source) : t('unknown');
    const rawText = value => h('code', null, value);
    const docOf = (result, root) => result?.ok && result.value?.schema === 1 && result.value.root === root ? result.value : null;

    // A disposed watch can still settle a pending read. Keep both callbacks behind its lifetime guard.
    function startOverviewWatch(remote, sessionId, onData, onError) {
      const lifetime = new AbortController();
      const signal = lifetime.signal;
      let stream;
      const done = (async () => {
        try {
          stream = remote.watch(sessionId, signal);
          for await (const data of stream) {
            if (signal.aborted) return;
            onData(data);
          }
          throw new Error('EOF');
        } catch (error) {
          if (!signal.aborted) onError(error);
        }
      })();
      return { done, dispose() {
        lifetime.abort();
        stream?.dispose();
      } };
    }

    function useOverview(remote, sessionId) {
      const [attempt, setAttempt] = React.useState(0);
      const [view, setView] = React.useState({});
      const live = React.useRef(null);
      const reconnect = () => {
        live.current = null;
        setView(previous => ({ data: previous.data, reconnecting: true }));
        setAttempt(value => value + 1);
      };
      React.useEffect(() => {
        if (!remote || !sessionId) return;
        const watch = startOverviewWatch(remote, sessionId, data => {
          live.current = data;
          setView({ data, connected: true });
        }, error => {
          live.current = null;
          setView(previous => ({ data: previous.data, error }));
        });
        return () => {
          live.current = null;
          watch.dispose();
        };
      }, [remote, sessionId, attempt]);
      return { ...view, live, reconnect, attempt };
    }

    function useDetail(load, stamp, key) {
      const [loaded, setLoaded] = React.useState(null);
      React.useEffect(() => {
        if (!stamp || !key) return;
        const controller = new AbortController();
        void (async () => {
          try {
            const result = await load(controller.signal);
            if (!controller.signal.aborted) setLoaded({ key, stamp, result });
          } catch (error) {
            if (!controller.signal.aborted) setLoaded({ key, stamp, result: { ok: false, error } });
          }
        })();
        return () => controller.abort();
      }, [load, stamp, key]);
      return loaded?.key === key ? { result: loaded.result, fresh: Boolean(stamp && loaded.stamp === stamp) } : {};
    }

    // run/list returns only id/kind/phase/state. Each generation shares one queue,
    // so navigation and snapshot refreshes do not start separate batches of concurrent requests.
    const READ_LIMIT = 3;
    function createRunReader(remote, sessionId, root) {
      let active = 0;
      const queue = [];
      const cache = new Map();
      const pump = () => {
        while (active < READ_LIMIT && queue.length) {
          const { task, signal, resolve, reject } = queue.shift();
          if (signal.aborted) { reject(signal.reason); continue; }
          active++;
          void task().then(resolve, reject).finally(() => { active--; pump(); });
        }
      };
      function read(header, stamp, signal) {
        const sameHeader = value => value?.kind === header.kind && value.phase === header.phase && value.state === header.state;
        const found = cache.get(header.id);
        // Even a completed chain can change without a corresponding change to its header.
        if (sameHeader(found) && found.stamp === stamp) return Promise.resolve(found.value);
        return new Promise((resolve, reject) => {
          queue.push({ signal, resolve, reject, task: async () => {
            const recent = cache.get(header.id);
            if (sameHeader(recent) && recent.stamp === stamp) return recent.value;
            const response = await remote.readRun(sessionId, header.id, signal);
            const doc = docOf(response, root);
            const value = header.kind === 'chain' ? rows(doc?.chains).find(chain => chain.id === header.id) : doc?.run;
            if (value?.id !== header.id || (header.kind === 'chain' && !addressFeature(value.address))) {
              throw response?.error ?? new Error('run/show');
            }
            if (!signal.aborted) cache.set(header.id, { kind: header.kind, state: value.state, phase: value.phase, stamp, value });
            return value;
          } });
          pump();
        });
      }
      return { read };
    }
    function addressFeature(address) {
      const parts = isString(address) ? address.split('/') : [];
      return parts.length === 2 && parts.every(Boolean) ? parts[0] : null;
    }
    async function readRuns(reader, headers, stamp, signal) {
      const records = Array(headers.length).fill(null);
      let next = 0;
      await Promise.all(Array.from({ length: Math.min(headers.length, READ_LIMIT) }, async () => {
        while (!signal.aborted && next < headers.length) {
          const index = next++;
          try { records[index] = await reader.read(headers[index], stamp, signal); }
          catch (_) { /* No ownership inference when run/show is unavailable. */ }
        }
      }));
      return { items: records.filter(Boolean), incomplete: records.some(value => !value) };
    }
    function useRuns(reader, headers, stamp) {
      const [loaded, setLoaded] = React.useState(null);
      React.useEffect(() => {
        if (!stamp || !headers.length) return;
        const controller = new AbortController();
        void readRuns(reader, headers, stamp, controller.signal).then(records => {
          if (!controller.signal.aborted) setLoaded({ stamp, headers, records });
        });
        return () => controller.abort();
      }, [reader, headers, stamp]);
      const current = loaded?.headers === headers ? loaded : null;
      return { items: current?.records.items ?? [], pending: Boolean(stamp && headers.length && current?.stamp !== stamp),
        incomplete: current?.records.incomplete ?? headers.length > 0 };
    }

    const unreadableFeatureFile = (feature, path) => Boolean(path) && rows(feature.issues)
      .some(issue => issue.code === 'unreadable' && issue.path === path && !positive(issue.line));
    function featureView(feature, t, showChange) {
      const issues = rows(feature.issues);
      const entries = rows(feature.rows);
      const registryUnknown = unreadableFeatureFile(feature, feature.registryPath);
      const contextUnknown = unreadableFeatureFile(feature, feature.contextPath);
      return h(React.Fragment, null,
        card(truth(feature.groomed, feature.groomedReason, 'grooming', 'groomed', 'notGroomed', t)),
        disclosure(t('context'), feature.contextPath && muted(rawText(feature.contextPath)),
          feature.context ? h('pre', null, feature.context) : muted(t(contextUnknown ? 'unreadable' : 'empty'))),
        block(t('registry'), registryUnknown ? null : entries.length,
          feature.registryPath && muted(rawText(feature.registryPath)),
          issues.length > 0 && h('div', { className: 'sdd-block' }, ...issues.map((issue, index) =>
            h('div', { key: index }, status(`${place(issue.path, issue.line)} — ${issue.message}`, false, 'warn')))),
          list(entries, t(registryUnknown ? 'unreadable' : 'empty'), row => h('li', { key: `${row.line}:${row.change}` },
            rowLink('change', row.change, row.source === 'active' ? () => showChange(row.change) : null,
              chips(badge(sourceLabel(row.source, t)), rows(row.dependencies).length > 0
                && muted(`${t('dependencies')}: ${row.dependencies.join(', ')}`)), {
              state: row.done === true ? 'done' : row.done === false ? 'open' : 'unknown',
              label: t(row.done === true ? 'checked' : row.done === false ? 'unchecked' : 'unknown'),
            }),
            h('details', { className: 'sdd-row-detail' }, h('summary', { 'aria-label': `${t('details')}: ${row.change}` }, t('details')),
              h('div', { className: 'sdd-block' }, row.intent && h('p', null, row.intent),
                meta(truth(row.groomed, row.groomedReason, 'grooming', 'groomed', 'notGroomed', t),
                  row.report ? info(t('accepted'), `${row.report.count}${row.report.last
                    ? ` · ${row.report.last.step} / ${t('attempt')} ${row.report.last.attempt} · ${row.report.last.time}` : ''}`)
                    : row.reportState && info(t('accepted'), t(row.reportState === 'missing' ? 'missingReport' : 'unknownReport'))),
                row.sourcePath && info(t('source'), rawText(row.sourcePath)))),
          ), 'ol')),
      );
    }

    function RunForm({ change, step, enabled, start, t }) {
      const [agent, setAgent] = React.useState('codex');
      const label = t(step ? 'runStep' : 'apply');
      return h('form', { 'aria-label': label, onSubmit: event => {
        event.preventDefault();
        if (enabled) start({ change, ...(step ? { step } : {}), agent });
      } },
      h('fieldset', { disabled: !enabled, className: step ? 'sdd-step-launch' : undefined },
        h('legend', { className: step ? 'sdd-sr-only' : undefined }, label),
        h('div', { className: 'sdd-controls sdd-run-controls' },
          field(t('executor'), h('select', { value: agent, onChange: event => setAgent(event.target.value) },
            ['codex', 'pi', 'omp'].map(value => h('option', { key: value, value }, value)))),
          h('button', { type: 'submit', className: 'sdd-primary' }, label))),
      );
    }

    const gateVersion = (generation, gate) => gate?.state === 'pending' && fieldsOf({
      change: gate.change, step: gate.step, attempt: gate.attempt, post: gate.post,
    }, gateFields) ? { generation, change: gate.change, step: gate.step, attempt: gate.attempt, post: gate.post } : null;
    const sameVersion = (shown, current) => Boolean(shown && current
      && ['generation', 'change', 'step', 'attempt', 'post'].every(key => shown[key] === current[key]));
    const gateRouteMismatch = (expected, current) => Boolean(expected && !sameVersion(expected, current));
    const writableSnapshot = (shown, live) => Boolean(shown?.writable && shown === live);
    function decisionPacket(draft, current, form) {
      const { action, version } = draft;
      if (!sameVersion(version, current)) return null;
      const { generation, ...coordinates } = version;
      const input = { action, ...coordinates };
      if (action === 'accept' && form.reason.trim()) input.reason = form.reason.trim();
      if (action === 'refine') input.kind = form.kind;
      if (action === 'comment') Object.assign(input, { file: form.file, line: Number(form.line), text: form.message });
      return decisionInput(input) ? input : null;
    }

    function confirmedDecision(doc, input) {
      if (!Array.isArray(doc?.gates) || doc.gates.length !== 1) return false;
      const [gate] = doc.gates;
      if (!record(gate) || !Object.keys(gateFields).every(key => gate[key] === input[key])) return false;
      switch (input.action) {
        case 'accept': return gate.state === 'accepted' && gate.reason === (input.reason?.toWellFormed() || null);
        case 'refine': return gate.state === 'refined' && gate.refine === input.kind;
        case 'rollback': return gate.state === 'rolled-back';
        case 'comment': {
          const note = Array.isArray(gate.comments) ? gate.comments.at(-1) : null;
          // Match the one-line comment returned by sdd, not the draft formatting.
          const text = input.text.toWellFormed().replace(/[\p{Cc}\p{Cf}]/gu, ' ').replace(/^\p{White_Space}+|\p{White_Space}+$/gu, '');
          return gate.state === 'pending' && note?.from === null && note.file === input.file.toWellFormed()
            && note.line === input.line && note.text === text;
        }
        default: return false;
      }
    }

    function versionView(version, t) {
      return meta(info(t('attempt'), version.attempt ?? t('unknown')),
        info(t('post'), version.post ? rawText(version.post) : t('unknown')));
    }
    const decisionClass = action => action === 'accept' ? 'sdd-primary' : action === 'rollback' ? 'sdd-danger' : undefined;
    const gateState = (state, t) => {
      switch (state) {
        case 'pending': return badge(t('awaiting'), 'warn');
        case 'accepted': return badge(t('gateAccepted'), 'good');
        case 'refined': return badge(t('gateRefined'), 'warn');
        case 'rolled-back': return badge(t('gateRolledBack'));
        case 'running': return badge(t('gateRunning'));
        case 'aborted': return badge(t('gateAborted'), 'warn');
        default: return badge(t('unknown'));
      }
    };
    const gateRows = (gates, empty, showGate, t, onOverview = false) => list(gates, empty, gate => h('li', { key: `${gate.change}/${gate.step}` },
      rowLink('gate', onOverview ? gate.change : `${t('step')} ${gate.step}`, () => showGate(gate.change, gate.step),
        chips(gateState(gate.state, t), muted(`${onOverview ? `${t('step')} ${gate.step} · ` : ''}${t('attempt')} ${gate.attempt}`)))));
    function GateForm({ draft, current, enabled, close, decide, t }) {
      const { action, version, files } = draft;
      const changed = !sameVersion(version, current);
      const [reason, setReason] = React.useState('');
      const [kind, setKind] = React.useState('doc');
      const [file, setFile] = React.useState(files[0]?.path ?? '');
      const [line, setLine] = React.useState('1');
      const [message, setMessage] = React.useState('');
      const [invalid, setInvalid] = React.useState(false);
      const legend = React.useRef(null);
      React.useEffect(() => { legend.current?.focus(); }, []);
      const submit = event => {
        event.preventDefault();
        if (!enabled || changed) return;
        const input = decisionPacket(draft, current, { reason, kind, file, line, message });
        if (!input) { setInvalid(true); return; }
        decide(input, version, event.currentTarget);
      };
      return h('form', { 'aria-label': t(action), onSubmit: submit, className: 'sdd-block' },
        h('fieldset', null,
          h('legend', { ref: legend, tabIndex: -1 }, t(action)),
          h('div', { className: 'sdd-block' }, versionView(version, t),
            action === 'accept' && field(t('optionalReason'), h('input', { value: reason, maxLength: 512,
              onChange: event => setReason(event.target.value) })),
            action === 'refine' && field(t('refineKind'), h('select', { value: kind, onChange: event => setKind(event.target.value) },
              ['doc', 'code', 'both'].map(value => h('option', { key: value, value }, t(value))))),
            action === 'rollback' && h('p', null, t('rollbackNote')),
            action === 'comment' && h(React.Fragment, null,
              field(t('file'), h('input', { value: file, required: true, maxLength: 512, onChange: event => setFile(event.target.value) })),
              field(t('line'), h('input', { type: 'number', min: 1, step: 1, value: line, required: true, onChange: event => setLine(event.target.value) })),
              field(t('commentText'), h('textarea', { rows: 3, value: message, required: true, maxLength: 4096,
                onChange: event => setMessage(event.target.value) })),
            ),
            h('div', { className: 'sdd-controls' }, h('button', { type: 'submit', className: decisionClass(action),
              disabled: !enabled || changed }, `${t('confirm')}: ${t(action)}`)),
          ),
        ),
        changed && status(t('gateChanged'), true), invalid && status(t('invalidForm'), true),
        h('div', { className: 'sdd-controls' }, button(t('cancel'), close, { className: 'sdd-quiet' })),
      );
    }
    function gateView(gate, t) {
      const files = rows(gate.files), findings = rows(gate.findings), comments = rows(gate.comments);
      const pending = gate.state === 'pending';
      const fileRow = item => h('li', { key: item.path }, h('div', { className: 'sdd-row' }, badge(item.status), rawText(item.path)));
      const shownFiles = 4;
      return h(React.Fragment, null,
        h('div', { className: `sdd-card${pending ? ' sdd-emphasis' : ''}`, 'data-tone': pending ? 'warn' : undefined },
          chips(gateState(gate.state, t)), gate.heading && h('strong', null, gate.heading), versionView(gate, t),
          gate.reason && info(t('reason'), gate.reason),
          gate.refine && info(t('refineKind'), t(isRefinement(gate.refine) ? gate.refine : 'unknown'))),
        block(t('checks'), null, card(gate.checks ? meta(info(t('phaseFast'), checkLabel(gate.checks.fast, t)),
          info(t('fullChecks'), checkLabel(gate.checks.full, t))) : muted(t('unknown')))),
        block(t('files'), files.length, files.length > 0 && muted(t('diffNote')),
          list(files.slice(0, shownFiles), t('filesNone'), fileRow),
          files.length > shownFiles && disclosure(`${t('moreFiles')} · ${files.length - shownFiles}`,
            list(files.slice(shownFiles), null, fileRow))),
        disclosure(`${t('resultNotes')} · ${findings.length + comments.length}`,
          block(t('findings'), findings.length,
            list(findings, t('empty'), (item, index) => h('li', { key: index }, h('div', { className: 'sdd-row' },
              h('div', { className: 'sdd-row-copy' }, muted(`${place(item.file, item.line)} · ${item.rule}`), h('p', null, item.message)))))),
          block(t('comments'), comments.length,
            list(comments, t('empty'), (item, index) => h('li', { key: index }, h('div', { className: 'sdd-row' },
              h('div', { className: 'sdd-row-copy' }, rawText(place(item.file, item.line)),
                item.from != null && muted(`${t('from')} ${item.from}`), h('pre', null, item.text))))))),
        disclosure(t('diagnostics'), info(t('pre'), gate.pre ? rawText(gate.pre) : t('unknown'))),
      );
    }

    const metric = (label, value, t) => h('div', { className: 'sdd-metric' }, muted(label),
      value ? h(React.Fragment, null, h('strong', null, `${value.done} / ${value.total}`), muted(`${t('remaining')}: ${value.open}`)) : t('unknown'));
    const stepEmpty = (label, message) => h('div', { className: 'sdd-controls sdd-step-empty' }, h('strong', null, label), muted(message));
    function stepProgress(section, t) {
      const { done, total, open } = section;
      const known = sectionMarker(section, t).state !== 'unknown';
      return h('div', { className: 'sdd-card sdd-step-progress' },
        h('div', { className: 'sdd-controls' }, muted(t('indexedTasks')), h('strong', null, known ? `${done} / ${total}` : t('unknown'))),
        known && total > 0 && h('progress', { 'aria-label': t('indexedTasks'), max: total, value: done }),
        known && muted(`${t('remaining')}: ${open}`));
    }
    function latestStepRun(run, partial, t, showRun, gates, showGate) {
      if (!run) return null;
      const gate = gateForRun(run, gates);
      return h('div', { className: 'sdd-card sdd-step-latest' },
        h('div', { className: 'sdd-controls' },
          h('strong', null, `${t(partial ? 'latestAvailable' : 'latestRun')} · ${run.attempt ?? t('unknown')}`), runStatus(run.state, t)),
        muted(`${t('phase')}: ${phaseLabel(run.phase, t)}`), run.reason && h('p', null, run.reason),
        h('div', { className: 'sdd-controls' }, button(t('openRun'), () => showRun(run.id)),
          gate && button(t('pendingGate'), () => showGate(gate), { className: 'sdd-primary' })));
    }
    const changeCheckState = change => new Map([
      ['checks-failed', 'failed'], ['checks-missing', 'missing'], ['checks-stale', 'stale'], ['checks-invalid', 'invalid'],
    ]).get(change.readyReason) ?? (change.ready === true ? 'passed' : 'unknown');
    const checkNames = new Map([
      ['passed', 'checksPassed'], ['failed', 'phaseFailed'], ['missing', 'checksMissing'], ['stale', 'checksStale'],
      ['invalid', 'checksInvalid'], ['unchecked', 'checksMissing'], ['timeout', 'checksTimeout'], ['error', 'checksError'],
    ]);
    const checkLabel = (state, t) => t(checkNames.get(state) ?? 'unknown');
    function graphNode(state) {
      const tone = ['done', 'accepted', 'saved'].includes(state) ? 'good' : state === 'current' ? 'live'
        : ['waiting', 'stopped', 'invalid'].includes(state) ? 'warn' : state === 'failed' ? 'bad' : undefined;
      return h('span', { className: 'sdd-graph-node', 'aria-hidden': true, 'data-tone': tone },
        state === 'saved' ? icon('partial', 12) : tone === 'good' ? icon('check', 12)
          : tone === 'bad' ? '×' : ['live', 'warn'].includes(tone) ? '•' : null);
    }
    const graphList = items => h('ol', { className: 'sdd-graph', role: 'list' }, items);
    const graphLine = (key, state, label, status, detail) => h('li', { key }, graphNode(state),
      h('div', { className: 'sdd-graph-row', 'aria-current': state === 'current' ? 'step' : undefined }, h('strong', null, label), status), detail);
    function changePipeline(change, sections, gates, t, showStep, showGate) {
      const stages = [];
      for (const section of sections) {
        if (!stepId(section)) continue;
        if (stages.at(-1)?.kind !== section.kind) stages.push({ kind: section.kind, steps: [] });
        stages.at(-1).steps.push({ section, gate: gates.find(gate => gate.step === stepId(section)) });
      }
      const check = changeCheckState(change);
      const stageName = { impl: 'implementation', review: 'reviewStage', fixes: 'fixesStage' };
      const sectionIds = new Set(sections.map(stepId));
      const unmatched = gates.filter(gate => hasPendingGate(gate) && !sectionIds.has(gate.step));
      return card(h('h2', null, t('pipeline')), unmatched.length > 0 && chips(...unmatched.map(gate =>
        button(`${t('pendingGate')}: ${gate.step}`, () => showGate(gate.change, gate.step), { key: gate.step, className: 'sdd-primary' }))),
      graphList([
        ...stages.map(({ kind, steps }, index) => {
          const pending = steps.map(({ gate }) => gate).filter(hasPendingGate);
          const accepted = steps.every(({ gate }) => gate?.state === 'accepted');
          return graphLine(`${kind}:${index}`, pending.length ? 'waiting' : accepted ? 'done' : 'unknown', t(stageName[kind]),
            pending.length ? chips(...pending.map(gate => button(pending.length === 1 ? t('pendingGate') : `${t('pendingGate')}: ${gate.step}`,
              () => showGate(gate.change, gate.step), { key: gate.step, className: 'sdd-primary' })))
              : accepted ? muted(t('gateAccepted')) : null);
        }),
        graphLine('full', check === 'passed' ? 'done' : check === 'failed' ? 'failed' : 'unknown', t('fullChecks'), muted(checkLabel(check, t))),
      ]), stages.length > 0 && disclosure(t('details'), list(stages.flatMap(({ steps }) => steps), null,
        ({ section, gate }) => h('li', { key: section.line }, rowLink(null, section.heading, () => showStep(stepId(section)),
          gate && gateState(gate.state, t), sectionMarker(section, t))))));
    }
    function changeView(change, t, showStep, gates, showGate, runForm) {
      const sections = rows(change.sections);
      return h(React.Fragment, null,
        changePipeline(change, sections, gates, t, showStep, showGate),
        card(meta(truth(change.ready, change.readyReason, 'readiness', 'ready', 'pending', t),
          info(t('mode'), `${change.mode?.value ?? t('unknown')}${change.mode?.reason ? ` — ${change.mode.reason}` : ''}`)),
          rows(change.readySections).length > 0 && muted(change.readySections.join(', ')), runForm),
        meta(metric(t('agentWork'), change.agent, t), metric(t('humanWork'), change.human, t)),
        disclosure(`${t('sections')} · ${sections.length}`, list(sections, t('empty'), item => h('li', { key: item.line },
          rowLink(null, item.heading, stepId(item) ? () => showStep(stepId(item)) : null,
            muted(item.kind), sectionMarker(item, t))))),
      );
    }

    function datedStepRuns(records) {
      return records.flatMap(run => {
        const time = isString(run?.started) ? Date.parse(run.started) : NaN;
        if (!run?.step || !isString(run.step) || !Number.isFinite(time)) return [];
        // RFC3339Nano in v1 preserves sub-millisecond precision that Date.parse discards.
        const fraction = /\.(\d{1,9})(?:Z|[+-]\d{2}:\d{2})$/.exec(run.started)?.[1] ?? '';
        const subMs = Number(fraction.padEnd(9, '0').slice(3));
        return [{ run, time, subMs }];
      }).sort((a, b) => b.time - a.time || b.subMs - a.subMs).map(({ run }) => run);
    }
    const recentStepRuns = records => datedStepRuns(records).slice(0, 2);
    const runLabel = (run, t) => run.address ?? (run.change && run.step ? `${run.change} / ${run.step}` : run.change)
      ?? t(run.kind === 'chain' ? 'runChainKind' : run.kind === 'step' ? 'runStepKind' : 'run');
    function overviewRuns(headers, saved, chains, known, t, showRun, setExpanded) {
      const recent = recentStepRuns(saved.items);
      const byId = new Map([...saved.items, ...chains.items].map(run => [run.id, run]));
      const remaining = headers.filter(header => !recent.some(run => run.id === header.id));
      return block(t('runs'), known ? headers.length : null,
        !known ? emptyState(t('unknown')) : headers.length === 0 ? emptyState(t('noRuns')) : h(React.Fragment, null,
          h('h3', null, t('recentStepRuns')),
          saved.pending ? muted(t('reading')) : saved.incomplete ? status(`${t('runsIncomplete')} ${t('historyPartial')}`, false, 'warn') : null,
          runListView(recent, t, showRun, true),
          !saved.pending && !saved.incomplete && !recent.length && muted(t('noRecentStepRuns')),
          remaining.length > 0 && h('details', { onToggle: event => setExpanded(event.currentTarget.open) },
            h('summary', null, `${t('allRuns')} · +${remaining.length}`),
            h('div', { className: 'sdd-block' }, chains.pending && muted(t('reading')),
              chains.incomplete && !chains.pending && muted(t('runsIncomplete')),
              runListView(remaining.map(header => byId.get(header.id) ?? header), t, showRun, true)))));
    }
    function runListView(runs, t, showRun, incomplete = false) {
      return list(runs, incomplete ? null : t('noRuns'), run => h('li', { key: run.id },
        rowLink('run', runLabel(run, t), () => showRun(run.id), h('span', { className: 'sdd-info' },
          chips(runStatus(run.state, t, run.kind === 'chain' || Boolean(run.address)), muted(phaseLabel(run.phase, t))),
          chips(positive(run.attempt) && muted(`${t('attempt')}: ${run.attempt}`),
            run.started && Number.isFinite(Date.parse(run.started))
              ? h('time', { dateTime: run.started, className: 'sdd-muted' }, new Date(run.started).toLocaleString(t('dateLocale')))
              : muted(rawText(run.id)))))));
    }
    const hasPendingGate = gate => gate?.state === 'pending' && inputText(gate.change) && inputText(gate.step)
      && positive(gate.attempt) && hash(gate.post);
    const gateForRun = (run, gates) => run?.gatePending === true && hash(run.post) ? gates.find(gate =>
      hasPendingGate(gate) && gate.change === run.change && gate.step === run.step
      && gate.attempt === run.attempt && gate.post === run.post) : undefined;

    const phaseNames = new Map([
      ['start', 'phaseStart'], ['agent', 'phaseAgent'], ['fast', 'phaseFast'], ['fix', 'phaseFix'],
      ['finish', 'phaseFinish'], ['full', 'phaseFull'], ['done', 'phaseRecorded'],
      ['claim', 'chainClaim'], ['link', 'links'], ['publish', 'chainPublish'], ['stopped', 'chainStopped'],
    ]);
    const phaseLabel = (phase, t) => t(phaseNames.get(phase) ?? 'unknown');
    function runStatus(state, t, chain = false) {
      switch (state) {
        case 'running': return badge(t('runRunning'));
        case 'pending': return chain ? badge(t('awaiting'), 'warn') : badge(t('runDone'), 'good');
        case 'complete': return badge(t(chain ? 'gateAccepted' : 'runDone'), 'good');
        case 'failed': return badge(t('runError'), 'bad');
        case 'interrupted': return badge(t('runInterrupted'), 'warn');
        case 'blocked': return badge(t('runBlocked'), 'warn');
        default: return badge(t('unknown'));
      }
    }
    function runPhases(run) {
      const step = Boolean(run.step);
      const repaired = run.fixes > 0 || run.phase === 'fix';
      const ids = step ? ['start', 'agent', 'fast', ...(repaired ? ['fix'] : []), 'finish'] : ['start', 'full'];
      const states = Object.fromEntries(ids.map(id => [id, 'unknown']));
      const mark = (state, ...phases) => phases.forEach(phase => { states[phase] = state; });
      const checked = (phase, value) => {
        mark(value === 'passed' ? 'done' : value === 'failed' ? 'failed' : value === 'invalid' ? 'invalid' : 'unknown', phase);
      };
      if (run.state === 'running' && ids.includes(run.phase)) {
        const current = run.phase;
        mark('current', current);
        if (current === 'start') mark('future', ...ids.slice(1));
        if (current !== 'start') mark('done', 'start');
        if (current === 'agent') {
          if (!run.checks?.fast && !repaired) mark('future', 'fast');
          mark('future', 'finish');
        }
        if (current === 'fast' || current === 'fix') mark('done', 'agent');
        if (current === 'fast' && repaired) mark('done', 'fix');
        if (current === 'fast' || current === 'fix') mark('future', 'finish');
        if (current === 'fix' || current === 'finish') checked('fast', run.checks?.fast?.state);
      } else if (run.phase === 'done') {
        // Fast checks share one node because the protocol does not report the pass number.
        if (step) {
          if (run.state === 'pending') mark('done', ...ids);
          checked('fast', run.checks?.fast?.state);
          if (hash(run.post)) mark('done', 'finish');
        } else {
          if (run.state === 'complete') mark('done', 'start');
          checked('full', run.checks?.full?.state);
        }
      }
      return ids.map(id => ({ id, state: states[id] }));
    }
    const phaseStateLabel = (state, t) => t(({ done: 'phaseDone', current: 'phaseCurrent', future: 'phaseFuture',
      failed: 'phaseFailed', invalid: 'checksInvalid', unknown: 'phaseUnknown' })[state]);
    function runPhaseView(run, t) {
      return card(h('h2', null, t('phaseTitle')), graphList(runPhases(run).map(({ id, state }) =>
        graphLine(id, state, phaseLabel(id, t), muted(phaseStateLabel(state, t))))));
    }
    function chainLinkState(run, link, index) {
      if (link.decision === 'accepted') return 'accepted';
      if (hash(link.commit)) return 'saved';
      const cursor = rows(run.links).findIndex(item => item.change === run.current);
      if (cursor >= 0 && cursor < index) return 'future';
      if (cursor >= 0 && cursor === index) return ['blocked', 'interrupted'].includes(run.state) ? 'stopped' : 'cursor';
      return 'unknown';
    }
    function chainGraph(run, t, openChange, activeChanges) {
      const links = rows(run.links);
      const labels = { accepted: 'gateAccepted', saved: 'linkSaved', stopped: 'runStopped', future: 'phaseFuture',
        cursor: 'linkCursor', unknown: 'phaseUnknown' };
      return block(t('links'), links.length, links.length ? card(graphList(links.map((link, index) => {
        const state = chainLinkState(run, link, index);
        const name = openChange && activeChanges.has(link.change)
          ? button(link.change, () => openChange(link.change), { className: 'sdd-quiet' }) : link.change;
        return graphLine(`${index}:${link.change}`, state, name, muted(t(labels[state])),
          disclosure(t('details'), link.handoff && info(t('handoff'), link.handoff),
            info(t('attempt'), link.attempt ?? t('unknown')),
            link.commit && info(t('chainCommit'), rawText(link.commit)),
            link.decision && info(t('decisions'), link.decision === 'accepted' ? t('gateAccepted') : rawText(link.decision))));
      }))) : emptyState(t('empty')));
    }
    function runView(run, t, openGate, openChange, activeChanges, gates, code) {
      const chain = Boolean(run.address);
      const gate = openGate && gateForRun(run, gates);
      return h(React.Fragment, null,
        card(chips(runStatus(run.state, t, chain), gate && gateState(gate.state, t), gate && button(t('pendingGate'),
          () => openGate(gate), { className: 'sdd-primary' })),
          !gate && openGate && run.gatePending === true && muted(t('runUnavailable')),
          meta(info(t('phase'), phaseLabel(run.phase, t)), (code ?? run.code) != null && info(t('outcomeCode'), rawText(code ?? run.code))),
          run.reason && info(t('reason'), run.reason)),
        chain ? h(React.Fragment, null,
          chainGraph(run, t, openChange, activeChanges), muted(t('chainsNote')),
        ) : h(React.Fragment, null,
          runPhaseView(run, t),
          card(meta(run.change && info(t('change'), rawText(run.change)), run.step && info(t('step'), rawText(run.step)),
            run.attempt != null && info(t('attempt'), run.attempt), info(t('executor'), rawText(run.agent)),
            run.model && info(t('model'), run.model), run.started && info(t('started'), run.started),
            run.finished && info(t('finished'), run.finished), run.fixes != null && info(t('fixes'), run.fixes),
            run.checks?.fast && info(t('phaseFast'), checkLabel(run.checks.fast.state, t)),
            run.checks?.full && info(t('fullChecks'), checkLabel(run.checks.full.state, t)))),
          run.tail && disclosure(t('output'), h('pre', null, run.tail)),
          (run.pre || run.post) && disclosure(t('diagnostics'), run.pre && info(t('pre'), rawText(run.pre)), run.post && info(t('post'), rawText(run.post))),
        ),
      );
    }

    const accessLost = error => ['sdd-panel/stale-generation', 'sdd-panel/session-changed', 'sdd-panel/session-unavailable',
      'sdd-panel/read-only', 'sdd-panel/sandbox-write-blocked', 'sdd-panel/scope-conflict',
      'sdd-panel/access-denied', 'remote-access/denied'].includes(error?.code);
    const outcomeUnknown = error => !isString(error?.code) || !error.code.startsWith('sdd-panel/')
      || ['sdd-panel/outcome-unknown', 'sdd-panel/disconnected', 'sdd-panel/unavailable', 'sdd-panel/response-schema'].includes(error.code);
    function runOutcome(state, code) {
      if (code === 19 || state === 'interrupted') return { key: 'runInterrupted', alert: true };
      if (code === 16 && state === 'pending') return { key: 'runPending', alert: false };
      if (code === 0 && state === 'complete') return { key: 'runCompleted', alert: false };
      return { key: 'runError', alert: true };
    }
    function confirmedRun(doc, sddCode, root, input) {
      const run = doc?.run;
      if (doc?.schema !== 1 || doc.root !== root || !record(run) || run.change !== input.change
        || (input.step !== undefined && run.step !== input.step) || run.agent !== input.agent
        || run.model !== (input.model?.toWellFormed() || null) || !isString(run.id) || !/^[a-z2-7]{26}$/.test(run.id)
        || !['running', 'pending', 'complete', 'failed', 'interrupted'].includes(run.state)
        || !Number.isSafeInteger(sddCode) || sddCode < 0 || typeof run.gatePending !== 'boolean') return false;
      if (run.gatePending && (!positive(run.attempt) || !hash(run.post) || !inputText(run.step))) return false;
      if (sddCode === 16) return run.state === 'pending' && run.phase === 'done' && run.gatePending;
      if (sddCode === 0) return run.state === 'complete' && run.phase === 'done' && run.step === null
        && !run.gatePending && run.checks?.full?.state === 'passed';
      return run.state !== 'pending' || run.gatePending;
    }
    const here = { kind: 'project' };
    const empty = [];

    function ProjectPanel({ remote, sessionId, overview, connected, live, reconnect, t }) {
      const { generation, root, gitRoot } = overview;
      const [path, setPath] = React.useState([]);
      const [projectRunsExpanded, setProjectRunsExpanded] = React.useState(false);
      const [draft, setDraft] = React.useState(null);
      const [notice, setNotice] = React.useState(null);
      const [busy, setBusy] = React.useState(false);
      const [epoch, refresh] = React.useState(0);
      const [blocked, setBlocked] = React.useState(false);
      const inflight = React.useRef(null);
      const invalidated = React.useRef(null);
      const lifetime = React.useRef(null);
      const heading = React.useRef(null);
      const lastFocused = React.useRef(here);
      const page = path.at(-1) ?? here;
      const go = route => {
        setDraft(null);
        setProjectRunsExpanded(false);
        setPath(previous => [...previous, route]);
      };
      const backTo = index => {
        setDraft(null);
        setPath(previous => previous.slice(0, index + 1));
      };
      const showChange = change => go({ kind: 'change', change });
      const showStep = step => go({ kind: 'step', change: page.change, step });
      const showGate = (change, step) => go({ kind: 'gate', change, step });
      const showRunGate = gate => go({ kind: 'gate', change: gate.change, step: gate.step, expected: gateVersion(generation, gate) });
      const openCurrentGate = () => {
        setDraft(null);
        setPath(previous => [...previous.slice(0, -1), { kind: 'gate', change: page.change, step: page.step }]);
      };
      const showRun = id => go({ kind: 'run', id });
      const featureName = path.findLast(item => item.kind === 'feature')?.name;
      const features = rows(overview.features?.features);
      const changes = rows(overview.changes?.changes);
      const allGates = rows(overview.gates?.gates);
      const runsKnown = Array.isArray(overview.runs?.runs);
      const headers = runsKnown ? overview.runs.runs : empty;
      const feature = features.find(item => item.name === featureName);
      const activeChanges = new Set(changes.map(item => item.name));
      const reader = React.useMemo(() => createRunReader(remote, sessionId, gitRoot), [remote, sessionId, gitRoot]);
      const stamp = React.useMemo(() => connected ? { overview, epoch } : null, [connected, overview, epoch]);
      const { kind: screen, change, step, id } = page;
      const isChange = screen === 'change' || screen === 'step';
      const expectedRun = rows(headers).find(item => item.id === id);
      const load = React.useCallback(signal => {
        if (screen === 'gate') return remote.readGate(sessionId, change, step, signal);
        if (screen === 'run') return expectedRun ? reader.read(expectedRun, stamp, signal).then(value => ({ ok: true, value })) : null;
        return remote.readChange(sessionId, change, signal);
      }, [remote, reader, sessionId, screen, change, step, expectedRun, screen === 'run' ? stamp : null]);
      const detail = useDetail(load, stamp, (isChange || screen === 'gate' || expectedRun) ? page : null);
      const detailDoc = docOf(detail.result, screen === 'gate' ? gitRoot : root);
      const doc = isChange && detailDoc && !changesShape(detailDoc) ? null : detailDoc;
      const changeDoc = rows(doc?.changes).find(item => item.name === change);
      const section = rows(changeDoc?.sections).find(item => stepId(item) === step);
      const gate = rows(doc?.gates).find(item => item.change === change && item.step === step);
      const version = gateVersion(generation, gate);
      const routeVersionChanged = gateRouteMismatch(page.expected, version);
      const changeGates = isChange ? allGates.filter(item => item.change === change) : empty;
      const relevantGates = step ? changeGates.filter(item => item.step === step) : changeGates;
      const launchBlock = changeGates.find(hasPendingGate) ?? changeGates.find(item => item.state === 'running');
      const targets = React.useMemo(() => {
        if (screen === 'feature') return headers.filter(item => item.kind === 'chain');
        if (screen === 'project' || screen === 'change' || screen === 'step') return headers.filter(item => item.kind === 'step');
        return empty;
      }, [headers, screen]);
      const savedRuns = useRuns(reader, targets, stamp);
      const expandedTargets = React.useMemo(() => screen === 'project' && projectRunsExpanded
        ? headers.filter(item => item.kind === 'chain') : empty, [screen, projectRunsExpanded, headers]);
      const overviewChains = useRuns(reader, expandedTargets, stamp);
      const writeEnabled = Boolean(connected && overview.writable && !blocked && !busy && detail.fresh);

      React.useEffect(() => {
        const controller = new AbortController();
        lifetime.current = controller;
        return () => { controller.abort(); lifetime.current = null; };
      }, []);
      React.useEffect(() => {
        if (lastFocused.current === page) return;
        lastFocused.current = page;
        heading.current?.focus();
      }, [page]);
      React.useEffect(() => {
        // Losing the observation channel means the result can no longer be inferred from it.
        if (!connected && inflight.current) {
          inflight.current.detached = true;
          setNotice({ key: 'unconfirmed', alert: true });
        }
      }, [connected]);

      async function submit(method, input, shown, originForm) {
        const owner = lifetime.current;
        if (!owner || owner.signal.aborted || inflight.current || !writeEnabled || invalidated.current === stamp
          || !writableSnapshot(overview, live.current)) return;
        // Both write paths are explicit user events. Never relabel a stale draft with a new post.
        if (method === 'decide' ? routeVersionChanged || !decisionInput(input) || !sameVersion(shown, version)
          : Boolean(launchBlock) || !runInput(input) || !changeDoc || (step && !section)) return;
        const request = { detached: false };
        inflight.current = request;
        setBusy(true);
        setNotice(null);
        try {
          const result = await remote[method](sessionId, generation, input, owner.signal);
          if (!result?.ok) throw result?.error;
          if (owner.signal.aborted || request.detached || live.current?.generation !== generation) return;
          if (method === 'run') {
            const { run: doc, sddCode } = result.value ?? {};
            if (!confirmedRun(doc, sddCode, gitRoot, input)) throw new Error('run');
            setNotice({ ...runOutcome(doc.run.state, sddCode), run: doc.run, code: sddCode });
          } else {
            if (!confirmedDecision(docOf(result, gitRoot), input)) throw new Error('decide');
            setDraft(value => value && sameVersion(value.version, shown) ? null : value);
            setNotice({ key: 'saved' });
            if (originForm?.contains(document.activeElement)) heading.current?.focus();
          }
        } catch (error) {
          if (owner.signal.aborted || request.detached || live.current?.generation !== generation) return;
          const code = error?.code;
          const conflict = method === 'decide' && code === 'sdd-panel/gate-conflict';
          if (conflict || outcomeUnknown(error) || accessLost(error)) {
            if (method === 'decide') setDraft(value => value && sameVersion(value.version, shown) ? null : value);
            if (originForm?.contains(document.activeElement)) heading.current?.focus();
          }
          if (accessLost(error)) setBlocked(true);
          setNotice({ alert: true, error, key: conflict ? 'conflict' : code === 'sdd-panel/busy' ? 'busy'
            : outcomeUnknown(error) ? 'unconfirmed' : null });
        } finally {
          inflight.current = null;
          if (!owner.signal.aborted) {
            if (request.detached || live.current?.generation !== generation) setNotice({ key: 'unconfirmed', alert: true });
            invalidated.current = stamp;
            setBusy(false);
            refresh(value => value + 1); // Read again; never replay a mutation, including on conflict.
          }
        }
      }

      const routeLabel = route => route.kind === 'gate' ? `${route.change} / ${route.step}`
        : route.kind === 'step' ? `${t('step')} ${route.step}` : route.name ?? route.change ?? route.id;
      const pendingGates = screen === 'project' ? allGates.filter(gate => gate.state === 'pending') : empty;
      const detailNotice = (isChange || screen === 'gate' || (screen === 'run' && expectedRun))
        && (detail.fresh && (detail.result?.ok === false || (screen !== 'run' && !doc))
          ? h(React.Fragment, null, status(diagnostic(detail.result?.error) || t('unreadable'), true),
            connected && button(t('reread'), () => refresh(value => value + 1)))
          : connected && !detail.fresh ? status(t('reading')) : null);
      const missing = detail.fresh && detail.result?.ok && doc ? h('p', null, t('noLongerListed')) : null;
      const runRecordsView = (name, isChain, predicate) => {
        const incomplete = savedRuns.incomplete || overview.runs == null;
        const items = savedRuns.items.filter(predicate);
        if (screen === 'step' && !savedRuns.pending && !incomplete && !items.length) return stepEmpty(t(name), t('noRuns'));
        return block(t(name), incomplete || savedRuns.pending ? null : items.length,
          isChain && muted(t('chainsNote')),
          savedRuns.pending ? status(t('reading')) : incomplete && status(t('runsIncomplete'), false, 'warn'),
          runListView(items, t, showRun, incomplete || savedRuns.pending),
        );
      };
      const openDraft = action => {
        if (!writeEnabled || !version || routeVersionChanged || !writableSnapshot(overview, live.current) || invalidated.current === stamp) return;
        setDraft({ action, version, files: rows(gate.files) });
      };
      const gateIssue = rows(overview.issues).find(issue => issue.part === 'gates');
      const scopeIssue = ['scope-unavailable', 'scope-conflict'].includes(gateIssue?.code) ? gateIssue : null;
      const writeIssue = rows(overview.issues).find(issue => issue.part === 'write');
      const pageTitle = screen === 'project' ? t('overviewTitle') : screen === 'step' ? section?.heading ?? routeLabel(page)
        : screen === 'run' && !scopeIssue && detail.result?.ok ? runLabel(detail.result.value, t) : routeLabel(page);
      const parent = path.at(-2);
      const savedNotice = notice?.run;
      const relatedRun = screen === 'run' ? savedNotice?.id === id
        : savedNotice?.change === change && (!step || step === savedNotice?.step);
      const visibleNotice = !savedNotice || (!scopeIssue && relatedRun) ? notice : null;
      const runGate = gateForRun(visibleNotice?.run, allGates);
      const atRunGate = screen === 'gate' && change === runGate?.change && step === runGate?.step;
      const gatesKnown = overview.gates != null;
      const gatesEmpty = t(gatesKnown ? 'noGates' : 'unknown');
      const gatesView = screen === 'step' && gatesKnown && !relevantGates.length ? stepEmpty(t('gates'), gatesEmpty)
        : block(t('gates'), gatesKnown ? relevantGates.length : null, gateRows(relevantGates, gatesEmpty, showGate, t));
      const stepRuns = screen === 'step' ? savedRuns.items.filter(run => run.change === change && run.step === step) : empty;
      const [latest] = recentStepRuns(stepRuns);
      const runForm = h(React.Fragment, null,
        launchBlock && h('div', { className: 'sdd-controls' }, muted(t(hasPendingGate(launchBlock) ? 'launchPending' : 'launchRunning')),
          hasPendingGate(launchBlock) && button(t('pendingGate'), () => showGate(launchBlock.change, launchBlock.step))),
        h(RunForm, { key: `${change}/${step ?? ''}`, change, step, enabled: writeEnabled && !launchBlock, start: input => submit('run', input), t }));
      return h(React.Fragment, null,
        h('header', { className: 'sdd-project' }, mark('project'), h('div', { className: 'sdd-project-body' },
          h('span', { className: 'sdd-type' }, t('moduleTitle')),
          h('details', { className: 'sdd-project-path' }, h('summary', { title: root }, root.split(/[\\/]/).filter(Boolean).at(-1) ?? root),
            muted(rawText(root))))),
        path.length > 0 && h('nav', { className: 'sdd-controls sdd-nav', 'aria-label': t('navigation') },
          button(t('overviewTitle'), () => backTo(-1), { className: 'sdd-quiet' }),
          parent && chevron(), parent && button(`${t('back')}: ${routeLabel(parent)}`, () => backTo(path.length - 2),
            { className: 'sdd-quiet', title: routeLabel(parent) })),
        h('header', { className: 'sdd-page' }, screen !== 'project' && h('span', { className: 'sdd-type' }, t(screen)),
          h('h1', { ref: heading, tabIndex: -1 }, pageTitle), screen === 'run' && muted(rawText(id))),
        connected && !overview.writable && status(writeIssue?.message ?? gateIssue?.message ?? t('readonly'), false, 'warn'),
        rows(overview.issues).length > 0 && disclosure(t('incomplete'), ...overview.issues.map((issue, index) =>
          h('p', { key: index }, `${issue.part} · ${issue.code}: ${issue.message}`))),
        (blocked || scopeIssue) && connected
          && h('div', { className: 'sdd-controls' }, button(t('reconnect'), reconnect)),
        busy && connected && status(t('running')),
        busy && connected && runListView(headers.filter(run => run.kind === 'step' && run.state === 'running'), t, showRun, true),
        visibleNotice && status([visibleNotice.key && t(visibleNotice.key), diagnostic(visibleNotice.error)].filter(Boolean).join(' '), visibleNotice.alert),
        visibleNotice?.run && h(React.Fragment, null,
          !atRunGate && (runGate ? h('div', { className: 'sdd-controls' },
            button(t('pendingGate'), () => showRunGate(runGate), { className: 'sdd-primary' }))
            : visibleNotice.run.gatePending && muted(t('runUnavailable'))),
          disclosure(runLabel(visibleNotice.run, t), muted(rawText(visibleNotice.run.id)),
            runView(visibleNotice.run, t, null, null, activeChanges, allGates, visibleNotice.code))),
        detailNotice,
        screen === 'project' && h(React.Fragment, null,
          !gatesKnown ? block(t('awaiting'), null, status(t('gateQueueUnknown'), false, 'warn'))
            : pendingGates.length > 0 && block(t('awaiting'), pendingGates.length, gateRows(pendingGates, null, showGate, t, true)),
          block(t('features'), overview.features == null ? null : features.length,
            list(features, t(overview.features == null ? 'unknown' : 'noFeatures'), item => h('li', { key: item.name },
              rowLink('feature', item.name, () => go({ kind: 'feature', name: item.name }), chips(truthBadge(item.groomed, 'groomed', 'notGroomed', t)))))),
          block(t('changes'), overview.changes == null ? null : changes.length,
            list(changes, t(overview.changes == null ? 'unknown' : 'noChanges'), item => h('li', { key: item.name },
              rowLink('change', item.name, () => showChange(item.name), chips(truthBadge(item.ready, 'ready', 'pending', t)))))),
          overviewRuns(headers, savedRuns, overviewChains, overview.runs != null, t, showRun, setProjectRunsExpanded),
        ),
        screen === 'feature' && (feature ? h(React.Fragment, null, featureView(feature, t, showChange),
          runRecordsView('chains', true, run => addressFeature(run.address) === feature.name))
          : emptyState(t(overview.features == null || rows(overview.issues).some(issue => issue.part === 'features')
            ? 'unreadable' : 'noLongerListed'))),
        screen === 'change' && h(React.Fragment, null,
          changeDoc ? h(React.Fragment, null, changeView(changeDoc, t, showStep, relevantGates, showGate, runForm), gatesView) : missing,
          runRecordsView('runs', false, run => run.change === change),
        ),
        screen === 'step' && h(React.Fragment, null,
          section ? h('div', { className: 'sdd-card sdd-step-work' }, stepProgress(section, t),
            latestStepRun(latest, savedRuns.pending || savedRuns.incomplete || overview.runs == null, t, showRun, relevantGates, showRunGate),
            runForm) : missing,
          h('div', { className: 'sdd-step-results' }, section && gatesView,
            stepRuns.length > 0 ? disclosure(`${t('allRuns')} · ${stepRuns.length}`,
              runRecordsView('runs', false, run => run.change === change && run.step === step))
              : runRecordsView('runs', false, run => run.change === change && run.step === step)),
        ),
        screen === 'gate' && h(React.Fragment, null,
          !scopeIssue && (gate ? gateView(gate, t) : missing),
          notice?.key === 'conflict' && version && detail.fresh && !scopeIssue && status(t('reviewVersion')),
          (draft || gate && !scopeIssue) && block(t('decisions'), null, draft
            ? h(GateForm, { draft, current: scopeIssue ? null : version, enabled: writeEnabled && !routeVersionChanged,
              close: () => { setDraft(null); heading.current?.focus(); }, decide: (input, shown, form) => submit('decide', input, shown, form), t })
            : routeVersionChanged ? card(status(t('gateVersionReplaced'), false, 'warn'),
              detail.fresh && button(t('openCurrentVersion'), openCurrentGate))
            : version ? h('div', { className: 'sdd-card sdd-gate-actions' }, muted(t('chooseDecision')),
              h('div', { className: 'sdd-controls' }, ['accept', 'refine', 'comment', 'rollback'].map(action =>
                button(t(action), () => openDraft(action), { key: action, className: decisionClass(action), disabled: !writeEnabled }))))
              : emptyState(t('noDecision'))),
        ),
        screen === 'run' && (!scopeIssue && detail.result?.ok ? runView(detail.result.value, t, showRunGate, showChange, activeChanges, allGates)
          : !expectedRun && emptyState(t(runsKnown ? 'noLongerListed' : 'unreadable'))),
      );
    }

    return {
      inject: ['slots', 'sidebarRightTabs', 'locale', 'remote'],
      async apply(ctx) {
        ctx.effect(() => ctx.locale.register(namespace, dictionaries));
        await ctx.remote.$mount(contribution);
        // The Remote field is a separate dependency and is only available after $mount.
        await ctx.inject(['slots', 'sidebarRightTabs', 'locale', 'remote', `remote.${service}`], scope => {
          const t = scope.locale.bind(namespace);
          const remote = scope.remote[service];
          function Panel({ sessionId }) {
            return h(SessionPanel, { key: sessionId, sessionId });
          }
          function SessionPanel({ sessionId }) {
            const overview = useOverview(remote, sessionId);
            const { data, connected, error, reconnect, live, attempt } = overview;
            const feedback = !connected && connectionFeedback(overview, remote && sessionId, t);
            return h('section', { 'aria-label': t('moduleTitle'), className: 'workflow-sdd' },
              h('style', null, css),
              h('div', { className: 'sdd-frame sdd-stack' },
                !data && h('header', { className: 'sdd-project' }, mark('project'), h('h1', null, t('moduleTitle'))),
                feedback && status(feedback.message, Boolean(error), data ? 'warn' : error ? 'bad' : undefined),
                feedback?.retryLabel && h('div', { className: 'sdd-controls' }, button(feedback.retryLabel, reconnect)),
                data && h(ProjectPanel, { key: `${attempt}:${data.generation}`, remote, sessionId, overview: data, connected, live, reconnect, t })),
            );
          }
          scope.effect(() => scope.sidebarRightTabs.register({
            id, kind, title: () => t('moduleTitle'),
            guide: [{ id: kind, order: 100, title: () => t('moduleTitle'), description: () => t('description') }],
          }));
          scope.slots.inject(slot, () => scope.slots.register({ name: slot, key: id, locale: namespace }, Panel));
        });
      },
    };
  },
});
