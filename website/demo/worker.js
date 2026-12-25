importScripts('./wasm_exec.js')

async function start() {
  const go = new Go()
  const response = await fetch('./engine.bin')
  if (!response.ok) throw new Error('Demo engine unavailable')
  const stream = response.body.pipeThrough(new DecompressionStream('gzip'))
  const module = await WebAssembly.instantiateStreaming(
    new Response(stream, { headers: { 'Content-Type': 'application/wasm' } }), go.importObject,
  )
  go.run(module.instance).finally(() => postMessage({ failed: true }))
  if (typeof demoRequest !== 'function') throw new Error('Demo initialization failed')
  postMessage({ ready: true })
}

const ready = start()
ready.catch(() => postMessage({ failed: true }))
onmessage = async ({ data }) => {
  try {
    await ready
    postMessage({ id: data.id, ...demoRequest(data.method, data.path, data.body) })
  } catch (error) {
    console.error('Demo engine failed', error)
    postMessage({ failed: true })
  }
}
