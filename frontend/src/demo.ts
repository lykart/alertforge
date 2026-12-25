const worker = new Worker(new URL('worker.js', document.baseURI))
let id = 0
let failed = false
const pending = new Map<number, (response: Response) => void>()

let loaded: (ok: boolean) => void
export const ready = new Promise<boolean>(resolve => { loaded = resolve })

function stop() {
  loaded(false)
  failed = true
  worker.terminate()
  for (const resolve of pending.values()) resolve(new Response(null, { status: 503 }))
  pending.clear()
}

worker.onerror = stop
worker.onmessage = ({ data }) => {
  if (data.failed) return stop()
  if (data.ready) return loaded(true)
  pending.get(data.id)?.(new Response(data.body, { status: data.status, headers: { 'Content-Type': data.type } }))
  pending.delete(data.id)
}

export async function request(req: Request) {
  const url = new URL(req.url)
  const body = await req.text()
  req.signal.throwIfAborted()
  if (failed) return new Response(null, { status: 503 })
  const key = ++id
  return new Promise<Response>((resolve, reject) => {
    const abort = () => {
      pending.delete(key)
      reject(req.signal.reason)
    }
    req.signal.addEventListener('abort', abort, { once: true })
    pending.set(key, response => {
      req.signal.removeEventListener('abort', abort)
      resolve(response)
    })
    worker.postMessage({ id: key, method: req.method, path: url.pathname.slice(url.pathname.indexOf('/api/v1/')) + url.search, body })
  })
}
