import { Buffer } from 'node:buffer'
import { addAbortListener } from 'node:events'
import { TextDecoder } from 'node:util'

const MAX_HEADER = 4 << 10
const MAX_BODY = 8 << 20
const MAX_PENDING = 64
const MAX_WRITE_BYTES = MAX_HEADER + MAX_BODY
const STDERR_TAIL = 4 << 10
const EXIT_DRAIN_MS = 250
const DELIMITER = Buffer.from('\r\n\r\n')
const utf8 = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true })

function failure(code, message, cause) {
  return Object.assign(new Error(message, { cause }), { code })
}

function protocolError(message) {
  return failure('SDD_PROTOCOL', message)
}

function abortError(signal) {
  const error = failure('ABORT_ERR', 'Ожидание ответа SDD отменено', signal.reason)
  error.name = 'AbortError'
  return error
}

function isRecord(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

function contentLength(header) {
  let length
  for (const line of header.toString('latin1').split('\r\n')) {
    const field = /^([!#$%&'*+.^_`|~\w-]+):([\t -~]*)$/.exec(line)
    if (!field) throw protocolError('Неверный заголовок кадра SDD')
    if (field[1].toLowerCase() !== 'content-length') continue
    const value = field[2].trim()
    if (length !== undefined || !/^\d+$/.test(value)) {
      throw protocolError('Неверный Content-Length кадра SDD')
    }
    length = Number(value)
  }
  if (length === undefined) throw protocolError('В кадре SDD нет Content-Length')
  if (length > MAX_BODY) throw protocolError('Тело кадра SDD превышает предел')
  return length
}

class FrameReader {
  #header = Buffer.allocUnsafe(MAX_HEADER)
  #headerUsed = 0
  #body
  #bodyUsed = 0

  get partial() {
    return this.#headerUsed !== 0 || this.#body !== undefined
  }

  push(chunk, receive) {
    if (!(chunk instanceof Uint8Array)) throw protocolError('stdout SDD должен передавать байты')
    for (let i = 0; i < chunk.length;) {
      if (this.#body === undefined) {
        const end = this.#headerUsed + 1
        this.#header[this.#headerUsed++] = chunk[i++]
        if (end >= DELIMITER.length && this.#header[end - 1] === DELIMITER.at(-1) &&
            this.#header.subarray(end - DELIMITER.length, end).equals(DELIMITER)) {
          const length = contentLength(this.#header.subarray(0, end - DELIMITER.length))
          this.#headerUsed = 0
          this.#body = Buffer.allocUnsafe(length)
        } else {
          if (end === MAX_HEADER) throw protocolError('Заголовок кадра SDD превышает предел')
          continue
        }
      }

      const count = Math.min(chunk.length - i, this.#body.length - this.#bodyUsed)
      this.#body.set(chunk.subarray(i, i + count), this.#bodyUsed)
      this.#bodyUsed += count
      i += count
      if (this.#bodyUsed !== this.#body.length) continue

      let message
      try {
        message = JSON.parse(utf8.decode(this.#body))
      } catch {
        throw protocolError('В кадре SDD нет корректного JSON в UTF-8')
      }
      this.#body = undefined
      this.#bodyUsed = 0
      if (!receive(message)) return
    }
  }
}

function encodeRequest(id, method, params) {
  let json
  try {
    json = JSON.stringify({ jsonrpc: '2.0', id, method, params })
  } catch (cause) {
    throw failure('SDD_REQUEST', 'Не удалось собрать запрос SDD', cause)
  }
  const length = Buffer.byteLength(json)
  if (length > MAX_BODY) throw failure('SDD_REQUEST', 'Тело запроса SDD превышает предел')
  const header = `Content-Length: ${length}\r\n\r\n`
  const frame = Buffer.from(header + json)
  return frame
}

function queueFull() {
  return failure('SDD_BUSY', 'Достигнут предел очереди запросов SDD')
}

function subscribe(listeners, listener) {
  const subscription = (value) => notify(listener, value)
  listeners.add(subscription)
  return () => { listeners.delete(subscription) }
}

function notify(listener, value) {
  try {
    const result = listener(value)
    if (result?.then) void Promise.resolve(result).catch(() => {})
  } catch {
    // A failing subscriber must not interrupt reads or block other subscribers.
  }
}

function watchPipe(stream, events) {
  for (const [event, listener] of Object.entries(events)) stream.on(event, listener)
  stream.once('close', () => {
    for (const [event, listener] of Object.entries(events)) stream.off(event, listener)
  })
}

// SddConnection uses only dedicated raw pipes. The Host handles version negotiation and
// shuts down the managed range; the transport neither starts the process nor sends signals.
export class SddConnection {
  #stdin
  #stdout
  #reader = new FrameReader()
  #pending = new Map()
  #nextID = 1
  #writing = 0
  #writeBytes = 0
  #notifications = new Set()
  #closeListeners = new Set()
  #closed
  #draining
  #drainTimer
  #stderr = Buffer.allocUnsafe(STDERR_TAIL)
  #stderrLength = 0
  #stderrCursor = 0

  constructor({ stdin, stdout, stderr, done }) {
    if (!stdin || !stdout || !stderr || typeof done?.then !== 'function') {
      throw new TypeError('Для SddConnection нужны три потока и Promise завершения процесса')
    }
    this.#stdin = stdin
    this.#stdout = stdout
    watchPipe(stdin, {
      error: (cause) => this.#stop(failure('SDD_STDIN', 'Сбой записи в stdin SDD', cause)),
      finish: this.#stdinClosed,
      close: this.#stdinClosed,
    })
    watchPipe(stdout, {
      error: (cause) => this.#stop(failure('SDD_STDOUT', 'Сбой чтения stdout SDD', cause)),
      end: this.#stdoutEnded,
      close: this.#stdoutClosed,
      data: this.#stdoutData,
    })
    watchPipe(stderr, { data: this.#stderrData, error: () => {} })
    void Promise.resolve(done).then(
      () => this.#drainOutput(failure('SDD_EXIT', 'Процесс SDD завершился')),
      (cause) => this.#stop(failure('SDD_PROCESS', 'Сбой управляемого процесса SDD', cause)),
    )
    if (stdout.readableEnded) this.#stdoutEnded()
    else if (stdout.destroyed) this.#stdoutClosed()
    else if (!stdin.writable) this.#stdinClosed()
  }

  // Snapshot of the last 4 KiB of raw stderr. Do not forward it to the Client.
  get diagnostics() {
    if (this.#stderrLength < STDERR_TAIL) return this.#stderr.toString('utf8', 0, this.#stderrLength)
    const bytes = Buffer.concat([this.#stderr.subarray(this.#stderrCursor), this.#stderr.subarray(0, this.#stderrCursor)])
    return bytes.toString('utf8')
  }

  async request(method, params = {}, { signal } = {}) {
    this.#checkRequest(signal)
    if (typeof method !== 'string' || !method || !isRecord(params)) {
      throw failure('SDD_REQUEST', 'Запрос SDD требует имени метода и объекта параметров')
    }
    if (!Number.isSafeInteger(this.#nextID)) {
      throw failure('SDD_REQUEST', 'Исчерпаны идентификаторы запросов SDD')
    }
    const id = this.#nextID++
    const frame = encodeRequest(id, method, params)
    // Serialization may have invoked a custom toJSON that called close or triggered an abort.
    this.#checkRequest(signal)
    if (this.#writeBytes + frame.length > MAX_WRITE_BYTES) throw queueFull()

    return new Promise((resolve, reject) => {
      const unsubscribe = signal && addAbortListener(signal, () => this.#settle(id, reject, abortError(signal)))
      this.#pending.set(id, { resolve, reject, unsubscribe })
      this.#writing++
      this.#writeBytes += frame.length
      const written = (cause) => {
        this.#writing--
        this.#writeBytes -= frame.length
        if (cause) this.#stop(failure('SDD_STDIN', 'Сбой записи в stdin SDD', cause))
      }
      try {
        this.#stdin.write(frame, written)
      } catch (cause) {
        written(cause)
      }
    })
  }

  onNotification(listener) {
    if (this.#closed) return () => {}
    return subscribe(this.#notifications, listener)
  }

  onClose(listener) {
    if (this.#closed) {
      notify(listener, this.#closed)
      return () => {}
    }
    return subscribe(this.#closeListeners, listener)
  }

  close() {
    this.#stop(failure('SDD_CLOSED', 'Соединение SDD закрыто клиентом'))
  }

  #checkRequest(signal) {
    if (this.#closed) throw this.#closed
    if (this.#draining) throw this.#draining
    if (signal?.aborted) throw abortError(signal)
    if (this.#pending.size >= MAX_PENDING || this.#writing >= MAX_PENDING) throw queueFull()
  }

  #settle(id, complete, value) {
    const entry = this.#pending.get(id)
    this.#pending.delete(id)
    entry?.unsubscribe?.[Symbol.dispose]()
    complete(value)
  }

  #receive = (message) => {
    if (!isRecord(message) || message.jsonrpc !== '2.0') throw protocolError('Неверный конверт JSON-RPC SDD')
    const hasResult = Object.hasOwn(message, 'result')
    const hasError = Object.hasOwn(message, 'error')
    if (!Object.hasOwn(message, 'id')) {
      if (typeof message.method !== 'string' || !message.method || hasResult || hasError ||
          (Object.hasOwn(message, 'params') && !isRecord(message.params))) {
        throw protocolError('Неверное уведомление JSON-RPC SDD')
      }
      const notification = { method: message.method, params: message.params }
      for (const listener of [...this.#notifications]) {
        if (this.#closed) break
        listener(notification)
      }
    } else {
      const { id, error } = message
      if ((typeof id !== 'string' && !Number.isFinite(id)) || hasResult === hasError || Object.hasOwn(message, 'method')) {
        throw protocolError('Неверный ответ JSON-RPC SDD')
      }
      if (hasError && (!isRecord(error) || !Number.isSafeInteger(error.code) || typeof error.message !== 'string')) {
        throw protocolError('Неверная ошибка JSON-RPC SDD')
      }
      // Late replies after an abort and replies with a duplicate id have no recipient.
      const entry = this.#pending.get(id)
      if (entry && hasError) {
        const rejection = Object.assign(new Error(error.message), { code: error.code, data: error.data })
        this.#settle(id, entry.reject, rejection)
      } else if (entry) {
        this.#settle(id, entry.resolve, message.result)
      }
    }
    return !this.#closed
  }

  #stdoutData = (chunk) => {
    try {
      this.#reader?.push(chunk, this.#receive)
    } catch (cause) {
      this.#stop(cause)
    }
  }

  #stderrData = (chunk) => {
    if (!(chunk instanceof Uint8Array)) return
    const bytes = chunk.subarray(Math.max(0, chunk.length - STDERR_TAIL))
    const first = Math.min(bytes.length, STDERR_TAIL - this.#stderrCursor)
    this.#stderr.set(bytes.subarray(0, first), this.#stderrCursor)
    this.#stderr.set(bytes.subarray(first), 0)
    this.#stderrCursor = (this.#stderrCursor + bytes.length) % STDERR_TAIL
    this.#stderrLength = Math.min(this.#stderrLength + bytes.length, STDERR_TAIL)
  }

  #stdinClosed = () => this.#drainOutput(failure('SDD_STDIN', 'stdin SDD закрыт'))

  #stdoutEnded = () => {
    const reason = this.#reader?.partial
      ? protocolError('stdout SDD закончился внутри кадра')
      : this.#draining ?? failure('SDD_EOF', 'stdout SDD закончился')
    this.#stop(reason)
  }

  #stdoutClosed = () => this.#stop(failure('SDD_STDOUT', 'stdout SDD потерян до EOF'))

  #drainOutput(reason) {
    if (this.#closed) return
    if (this.#draining?.code !== 'SDD_EXIT') this.#draining = reason
    if (this.#drainTimer !== undefined) return
    // done signals that the command exited, not that its pipe has been drained.
    // Read buffered replies until EOF, but don't wait forever if stdout stays open.
    this.#drainTimer = setTimeout(() => this.#stdoutEnded(), EXIT_DRAIN_MS)
  }

  #stop(reason) {
    if (this.#closed) return
    this.#closed = reason
    clearTimeout(this.#drainTimer)
    this.#reader = undefined
    this.#stdout.off('data', this.#stdoutData)
    this.#stdout.resume()
    this.#notifications.clear()
    for (const [id, entry] of this.#pending) this.#settle(id, entry.reject, reason)
    if (this.#stdin.writable) {
      try {
        this.#stdin.end()
      } catch {
        // The handle owner can still use the normal shutdown escalation sequence.
      }
    }
    const listeners = [...this.#closeListeners]
    this.#closeListeners.clear()
    for (const listener of listeners) listener(reason)
  }
}
