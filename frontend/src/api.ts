import createClient from 'openapi-fetch'
import type { components, paths } from './generated/schema'

type Schemas = components['schemas']
export type Alert = Schemas['Alert']
export type Change = Schemas['TimelineItem']
export type Source = Schemas['Source']
export type History = Schemas['History']

let authorization = ''
let session = new AbortController()

export function setAuthorization(value: string) {
  session.abort()
  session = new AbortController()
  authorization = value
}

export const api = createClient<paths>({
  baseUrl: '',
  credentials: 'omit',
  cache: 'no-store',
  fetch(request) {
    if (authorization) request.headers.set('Authorization', authorization)
    return fetch(request, { signal: AbortSignal.any([request.signal, session.signal]) })
  },
})

export function unwrap<T>(result: { data?: T; response: Response }): T {
  const { data, response } = result
  if (response.ok && data !== undefined) return data
  switch (response.status) {
    case 400:
      throw new Error('Invalid request (400). Check the filters and date range.')
    case 401:
      throw new Error('Unauthorized (401). Open Reader access to add or update your credentials.')
    case 404:
      throw new Error('Not found (404). The alert may be missing from history or the read API may be disabled.')
    case 413:
      throw new Error('Recording too large (413). Select a shorter interval or narrow the source and labels.')
    case 503:
      throw new Error('Service unavailable (503). History may be offline or the server busy. Try again shortly.')
    default:
      throw new Error(`Unexpected API response (${response.status}). Try refreshing the page.`)
  }
}
