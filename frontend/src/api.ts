import createClient from 'openapi-fetch'
import type { components, paths } from './generated/schema'
import type { Translate } from './i18n'
import { routePrefix } from './paths'

type Schemas = components['schemas']
export type Alert = Schemas['Alert']
export type Change = Schemas['TimelineItem']
export type Source = Schemas['Source']
export type History = Schemas['History']

let authorization = ''
let session = new AbortController()
export type ReaderMethod = 'Basic' | 'Bearer'
export const access = { oidc: false, authenticated: false, audit: false, readerMethods: [] as ReaderMethod[] }

export async function loadAccess() {
  if (import.meta.env.MODE === 'demo') return
  const response = await fetch(`${routePrefix}/auth/session`, { cache: 'no-store', signal: AbortSignal.timeout(5000) })
  if (!response.ok) return
  const settings = await response.json()
  access.oidc = settings.oidc === true
  access.authenticated = settings.authenticated === true
  access.audit = settings.audit === true
  if (Array.isArray(settings.readerMethods)) {
    access.readerMethods = settings.readerMethods.filter((m: unknown) => m === 'Basic' || m === 'Bearer')
  }
}

export function setAuthorization(value: string) {
  session.abort()
  session = new AbortController()
  authorization = value
}

export const api = createClient<paths>({
  baseUrl: routePrefix,
  cache: 'no-store',
  fetch(request) {
    if (import.meta.env.MODE === 'demo') return import('./demo').then(module => module.request(request))
    if (authorization) request.headers.set('Authorization', authorization)
    return fetch(request, {
      credentials: request.headers.has('Authorization') ? 'omit' : 'same-origin',
      signal: AbortSignal.any([request.signal, session.signal]),
    })
  },
})

class APIError extends Error {
  constructor(message: string, readonly russian: string) {
    super(message)
  }
}

export function errorText(error: Error, t: Translate) {
  return error instanceof APIError ? t(error.message, error.russian) : error.message
}

export function unwrap<T>(result: { data?: T; response: Response }): T {
  const { data, response } = result
  if (response.ok && data !== undefined) return data
  switch (response.status) {
    case 400:
      throw new APIError('Invalid request (400). Check the filters and date range.', 'Некорректный запрос (400). Проверьте фильтры и диапазон дат.')
    case 401:
      if (access.oidc) throw new APIError('Session expired. Reload to sign in.', 'Сессия истекла. Обновите страницу для входа.')
      if (!access.readerMethods.length) throw new APIError('Unauthorized (401). Check your browser login or reload.', 'Требуется авторизация (401). Проверьте вход в браузере или обновите страницу.')
      throw new APIError('Unauthorized (401). Open Reader access to add or update your credentials.', 'Требуется авторизация (401). Проверьте учётные данные в разделе «Доступ к API».')
    case 403:
      throw new APIError('Access denied (403). Check your assigned roles.', 'Доступ запрещён (403). Проверьте назначенные роли.')
    case 404:
      throw new APIError('Not found (404). The alert may be missing from history or the read API may be disabled.', 'Не найдено (404). Возможно, алерта нет в истории или API чтения отключён.')
    case 413:
      throw new APIError('Recording too large (413). Select a shorter interval or narrow the source and labels.', 'Слишком большой объём данных (413). Сократите интервал или уточните источник и метки.')
    case 503:
      throw new APIError('Service unavailable (503). History may be offline or the server busy. Try again shortly.', 'Сервис недоступен (503). Возможно, хранилище истории отключено или сервер занят. Повторите попытку позже.')
    default:
      throw new APIError(`Unexpected API response (${response.status}). Try refreshing the page.`, `Неожиданный ответ API (${response.status}). Обновите страницу.`)
  }
}
