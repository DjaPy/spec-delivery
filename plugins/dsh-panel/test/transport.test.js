import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { once } from 'node:events'
import { PassThrough, Writable } from 'node:stream'
import { setImmediate } from 'node:timers/promises'
import { test } from 'node:test'
import { SddConnection } from '../transport.js'

// Simulate an existing handle without starting a process.
function fixture(t, write) {
  const requests = []
  const stdin = new Writable({
    write(chunk, _encoding, callback) {
      requests.push(chunk)
      if (write) write(callback)
      else callback()
    },
  })
  const stdout = new PassThrough()
  const stderr = new PassThrough()
  let exit, fail
  const done = new Promise((resolve, reject) => {
    exit = resolve
    fail = reject
  })
  const connection = new SddConnection({
    stdin, stdout, stderr, done,
    terminate() { assert.fail('Завершением процесса владеет Host') },
  })
  t.after(() => {
    connection.close()
    stdin.destroy()
    stdout.destroy()
    stderr.destroy()
    exit({ exitCode: 0, signal: null })
  })
  return { connection, stdin, stdout, stderr, requests, exit, fail }
}

function frameBody(body, extraHeader = '') {
  const header = Buffer.from(`Content-Length: ${body.length}\r\n${extraHeader}\r\n`)
  return Buffer.concat([header, body])
}

function frame(message) {
  const body = Buffer.from(JSON.stringify({ jsonrpc: '2.0', ...message }))
  return frameBody(body)
}

function requestFrom(chunk) {
  const separator = '\r\n\r\n'
  const end = chunk.indexOf(separator)
  assert.notEqual(end, -1)
  const header = chunk.toString('ascii', 0, end)
  const body = chunk.subarray(end + separator.length)
  assert.equal(header, `Content-Length: ${body.length}`)
  const request = JSON.parse(body.toString('utf8'))
  return request
}

test('Коррелирует ответы не по порядку, читает разрезанные и склеенные кадры', async (t) => {
  const { connection, stdout, requests } = fixture(t)
  const handshake = connection.request('initialize', { protocol: 1 })
  const init = requestFrom(requests[0])
  assert.deepEqual(init, { jsonrpc: '2.0', id: init.id, method: 'initialize', params: { protocol: 1 } })
  const hello = { protocol: 1, root: '/проект', methods: ['status', 'run/show'] }
  const initReply = frame({ id: init.id, result: hello })
  for (const byte of initReply) stdout.write(Buffer.of(byte))
  assert.deepEqual(await handshake, hello)

  const first = connection.request('status', { change: 'решение' })
  const second = connection.request('run/show', { id: 'прогон-1' })
  await setImmediate()
  const read = requestFrom(requests[1])
  const run = requestFrom(requests[2])
  assert.notEqual(read.id, run.id)
  assert.deepEqual(read.params, { change: 'решение' })

  const notifications = []
  const dispose = connection.onNotification((msg) => notifications.push(msg))
  const state = { method: 'state/changed', params: { initial: false } }
  const progress = { method: 'run/progress', params: { id: 'прогон-1', kind: 'step', phase: 'run' } }
  const lastReply = frame({ id: read.id, result: { changes: ['решение'] } })
  const split = lastReply.indexOf('решение') + 1
  stdout.write(Buffer.concat([frame(state), frame({ id: run.id, result: null }), frame(progress), lastReply.subarray(0, split)]))
  assert.equal(await second, null)
  assert.deepEqual(notifications, [state, progress])
  dispose()
  const unknown = frame({ id: `${read.id}`, result: 'тип id не совпадает' })
  stdout.write(Buffer.concat([lastReply.subarray(split), unknown, frame(state)]))
  assert.deepEqual(await first, { changes: ['решение'] })
  assert.deepEqual(notifications, [state, progress])
  assert.equal(requests.length, 3)
})

test('Возвращает машинные данные прикладной ошибки и не закрывает соединение', async (t) => {
  const { connection, stdout, requests } = fixture(t)
  const write = connection.request('gate/accept', { attempt: 1, post: 'v1' })
  const { id } = requestFrom(requests[0])
  const error = { code: -32001, message: 'Гейт изменился', data: { kind: 'gate-conflict', sddCode: 17 } }
  stdout.write(frame({ id, error }))
  await assert.rejects(write, error)

  const read = connection.request('gate/show')
  await setImmediate()
  const { id: nextID, params } = requestFrom(requests[1])
  assert.deepEqual(params, {})
  stdout.write(frame({ id: nextID, result: false }))
  assert.equal(await read, false)
  assert.equal(requests.length, 2)
})

test('Обработчик уведомлений не может остановить других подписчиков или корреляцию', async (t) => {
  const { connection, stdout, requests } = fixture(t)
  const seen = []
  connection.onNotification(() => { throw new Error('синхронный сбой') })
  connection.onNotification(async () => { throw new Error('асинхронный сбой') })
  connection.onNotification((value) => seen.push(value))
  const pending = connection.request('status')
  const { id } = requestFrom(requests[0])
  const notice = { method: 'gate/pending', params: { change: 'изменение' } }
  stdout.write(Buffer.concat([frame(notice), frame({ id, result: 0 })]))
  assert.equal(await pending, 0)
  assert.deepEqual(seen, [notice])
})

test('stderr остаётся раздельным: хранится только хвост, а похожий на кадр текст не разбирается', async (t) => {
  const { connection, stdout, stderr, requests } = fixture(t)
  const pending = connection.request('status')
  const { id } = requestFrom(requests[0])
  const fake = frame({ id, result: 'подделка' })
  const limit = 4 << 10
  const tail = 'конец'
  stderr.write(Buffer.alloc(limit * 2, 'x'))
  stderr.write(fake)
  const tailBytes = Buffer.from(tail)
  stderr.write(tailBytes.subarray(0, 1))
  stderr.end(tailBytes.subarray(1))
  assert.equal(connection.diagnostics, 'x'.repeat(limit - fake.length - tailBytes.length) + fake.toString('utf8') + tail)
  stdout.write(frame({ id, result: 'настоящий ответ' }))
  assert.equal(await pending, 'настоящий ответ')
})

test('Принимает точные границы заголовка и тела', async (t) => {
  const { connection, stdout, requests } = fixture(t)
  const pending = connection.request('status')
  const { id } = requestFrom(requests[0])
  const headerLimit = 4 << 10
  const bodyLimit = 8 << 20
  const expected = { project: 'данные' }
  const json = Buffer.from(JSON.stringify({ jsonrpc: '2.0', id, result: expected }))
  const body = Buffer.alloc(bodyLimit, ' ')
  body.set(json)
  const emptyHeaderLength = Buffer.byteLength(`Content-Length: ${body.length}\r\nX-Extra: \r\n\r\n`)
  const exchange = frameBody(body, `X-Extra: ${'z'.repeat(headerLimit - emptyHeaderLength)}\r\n`)
  assert.equal(exchange.length, headerLimit + bodyLimit)
  stdout.write(exchange)
  assert.deepEqual(await pending, expected)
})

test('Отклоняет исходящие аргументы и превышение лимита без записи или разрыва', async (t) => {
  const { connection, stdout, requests } = fixture(t)
  const bodyLimit = 8 << 20
  const circular = {}
  circular.self = circular
  for (const [method, params] of [
    ['status', []], ['', {}], ['status', circular], ['status', { value: 'я'.repeat(bodyLimit / 2) }],
  ]) {
    await assert.rejects(connection.request(method, params), { code: 'SDD_REQUEST' })
  }
  assert.equal(requests.length, 0)
  const valid = connection.request('status')
  const { id } = requestFrom(requests[0])
  stdout.write(frame({ id, result: 'ок' }))
  assert.equal(await valid, 'ок')
})

test('При невосстановимом повреждении останавливается, не пересинхронизируется и не повторяет запрос', async (t) => {
  const invalidUtf8 = Buffer.from('{"jsonrpc":"2.0","id":1,"result":"_"}')
  invalidUtf8[invalidUtf8.indexOf('_')] = 0xff
  const oversizedLength = (8 << 20) + 1
  const headerLimit = 4 << 10
  const minHeaderLength = Buffer.byteLength('Content-Length: 1\r\nX-Extra: \r\n\r\n')
  const extra = 'x'.repeat(headerLimit - minHeaderLength + 1)
  const cases = [
    ['лишний байт заголовка', Buffer.from(`Content-Length: 1\r\nX-Extra: ${extra}\r\n\r\n`)],
    ['тело выше предела', Buffer.from(`Content-Length: ${oversizedLength}\r\n\r\n`)],
    ['нецелая длина', Buffer.from('Content-Length: 1.5\r\n\r\n')],
    ['отрицательная длина', Buffer.from('Content-Length: -1\r\n\r\n')],
    ['два заголовка длины', Buffer.from('Content-Length: 1\r\ncontent-length: 1\r\n\r\n')],
    ['нет заголовка длины', Buffer.from('X-Extra: 1\r\n\r\n')],
    ['пустое тело', Buffer.from('Content-Length: 0\r\n\r\n')],
    ['невалидный UTF-8 внутри JSON-строки', frameBody(invalidUtf8)],
    ['невалидный JSON', frameBody(Buffer.from('{'))],
    ['батч', frameBody(Buffer.from('[]'))],
    ['ответ одновременно с result и error', frame({ id: 1, result: {}, error: { code: 1, message: 'ошибка' } })],
    ['отсутствующий result', frame({ id: 1 })],
    ['отсутствующая версия', frameBody(Buffer.from('{"id":1,"result":1}'))],
    ['невалидное уведомление', frame({ method: 'state/changed', params: [] })],
  ]
  for (const [name, broken] of cases) {
    await t.test(name, async (child) => {
      const { connection, stdout, requests } = fixture(child)
      const rejected = connection.request('apply', { change: 'x', agent: 'fake' })
      const { id } = requestFrom(requests[0])
      const reported = []
      connection.onClose((reason) => reported.push(reason))
      stdout.write(Buffer.concat([broken, frame({ id, result: 'не должен читаться' })]))
      await assert.rejects(rejected, { code: 'SDD_PROTOCOL' })
      await assert.rejects(connection.request('status'), { code: 'SDD_PROTOCOL' })
      assert.equal(reported.length, 1)
      assert.equal(requests.length, 1)
    })
  }
})

test('Abort до записи и после неё: нет отмены на проводе, поздний ответ не влияет на следующий запрос', async (t) => {
  const { connection, stdout, requests } = fixture(t)
  const old = new AbortController()
  old.abort('причина')
  await assert.rejects(connection.request('status', {}, { signal: old.signal }), {
    name: 'AbortError', code: 'ABORT_ERR', cause: 'причина',
  })
  assert.equal(requests.length, 0)

  const live = new AbortController()
  const pending = connection.request('step/run', { change: 'x', step: 1 }, { signal: live.signal })
  const { id } = requestFrom(requests[0])
  live.abort()
  await assert.rejects(pending, { name: 'AbortError' })
  const next = connection.request('status')
  await setImmediate()
  const { id: nextID } = requestFrom(requests[1])
  stdout.write(Buffer.concat([frame({ id, result: 'поздно' }), frame({ id: nextID, result: 'свежее' })]))
  assert.equal(await next, 'свежее')
  assert.equal(requests.length, 2)
})

test('Ограничивает pending и освобождает место при завершении запроса', async (t) => {
  const { connection, stdout, requests } = fixture(t)
  const maxPending = 64
  const pending = Array.from({ length: maxPending }, () => connection.request('status'))
  const outcomes = Promise.allSettled(pending)
  await assert.rejects(connection.request('status'), { code: 'SDD_BUSY' })
  await setImmediate()
  assert.equal(requests.length, maxPending)

  const { id } = requestFrom(requests[0])
  stdout.write(frame({ id, result: 'первый' }))
  assert.equal(await pending[0], 'первый')
  const next = connection.request('status')
  await setImmediate()
  assert.equal(requests.length, maxPending + 1)
  const { id: lastID } = requestFrom(requests[maxPending])
  stdout.write(frame({ id: lastID, result: 'новый' }))
  assert.equal(await next, 'новый')

  connection.close()
  const settled = await outcomes
  assert.equal(settled.filter(({ reason }) => reason?.code === 'SDD_CLOSED').length, maxPending - 1)
})

test('Ограничивает байты записи при противодавлении даже после локальной отмены', async (t) => {
  let doneWriting
  const { connection, stdout, requests } = fixture(t, (callback) => { doneWriting = callback })
  const signal = new AbortController()
  const params = { change: 'x'.repeat(5 << 20) }
  const pending = connection.request('status', params, { signal: signal.signal })
  signal.abort()
  await assert.rejects(pending, { code: 'ABORT_ERR' })
  await assert.rejects(connection.request('status', params), { code: 'SDD_BUSY' })
  assert.equal(requests.length, 1)
  doneWriting()
  await setImmediate()

  const valid = connection.request('status', params)
  assert.equal(requests.length, 2)
  const { id } = requestFrom(requests[1])
  doneWriting()
  stdout.write(frame({ id, result: true }))
  assert.equal(await valid, true)
})

test('EOF, потеря stdout, stdin EPIPE и отказ done завершают все запросы', async (t) => {
  const cases = [
    ['чистый EOF', ({ stdout }) => stdout.end(), 'SDD_EOF'],
    ['EOF внутри заголовка', ({ stdout }) => stdout.end('Content-Len'), 'SDD_PROTOCOL'],
    ['EOF внутри тела', ({ stdout }) => stdout.end('Content-Length: 10\r\n\r\n{"id"'), 'SDD_PROTOCOL'],
    ['потеря stdout', ({ stdout }) => stdout.destroy(), 'SDD_STDOUT'],
    ['ошибка stdout', ({ stdout }) => stdout.destroy(new Error('stdout')), 'SDD_STDOUT'],
    ['stdin EPIPE', ({ stdin }) => stdin.destroy(Object.assign(new Error('EPIPE'), { code: 'EPIPE' })), 'SDD_STDIN'],
    ['ошибка провайдера', ({ fail }) => fail(new Error('spawn')), 'SDD_PROCESS'],
  ]
  for (const [name, stop, code] of cases) {
    await t.test(name, async (child) => {
      const handle = fixture(child)
      const { connection } = handle
      const first = connection.request('status')
      const second = connection.request('gate/refine')
      const outcomes = Promise.allSettled([first, second])
      stop(handle)
      for (const result of await outcomes) {
        assert.equal(result.status, 'rejected')
        assert.equal(result.reason.code, code)
      }
      await assert.rejects(connection.request('status'), { code })
    })
  }
})

test('Ошибка callback записи завершает соединение и не возобновляет запись', async (t) => {
  let doneWriting
  const { connection, requests } = fixture(t, (callback) => { doneWriting = callback })
  const failure = new Error('ошибка pipe')
  const pending = connection.request('step/run')
  doneWriting(failure)
  await assert.rejects(pending, { code: 'SDD_STDIN', cause: failure })
  await assert.rejects(connection.request('status'), { code: 'SDD_STDIN' })
  assert.equal(requests.length, 1)
})

test('После done обрабатывает остаток stdout, запрещая новые записи', async (t) => {
  const { connection, stdout, requests, exit } = fixture(t)
  const reply = connection.request('status')
  const missing = connection.request('apply')
  const lost = assert.rejects(missing, { code: 'SDD_EXIT' })
  const { id } = requestFrom(requests[0])
  exit({ exitCode: 0, signal: null })
  await setImmediate()
  await assert.rejects(connection.request('status'), { code: 'SDD_EXIT' })
  stdout.end(frame({ id, result: 'последний ответ' }))
  assert.equal(await reply, 'последний ответ')
  await lost
})

test('После done не ждёт бесконечно оставшийся открытым stdout', { timeout: 2_000 }, async (t) => {
  const { connection, exit } = fixture(t)
  const pending = connection.request('status')
  exit({ exitCode: 1, signal: null })
  await assert.rejects(pending, { code: 'SDD_EXIT' })
})

test('close отправляет stdin EOF, закрывает один раз и не посылает сигналов процессу', async (t) => {
  const { connection, stdin, stdout, requests, exit } = fixture(t)
  const terminal = []
  const notifications = []
  const first = connection.onClose(() => terminal.push('отписан'))
  first()
  connection.onClose(() => { throw new Error('ошибка обработчика') })
  connection.onClose((reason) => terminal.push(reason.code))
  connection.onNotification((notification) => notifications.push(notification))
  const pending = connection.request('gate/accept')
  const { id } = requestFrom(requests[0])
  const finished = once(stdin, 'finish')
  connection.close()
  connection.close()
  await assert.rejects(pending, { code: 'SDD_CLOSED' })
  await finished
  stdout.end(Buffer.concat([frame({ id, result: {} }), frame({ method: 'state/changed', params: {} })]))
  exit({ exitCode: 0, signal: null })
  connection.onClose((reason) => terminal.push(`поздний: ${reason.code}`))()
  assert.deepEqual(terminal, ['SDD_CLOSED', 'поздний: SDD_CLOSED'])
  assert.deepEqual(notifications, [])
  assert.equal(requests.length, 1)
})
