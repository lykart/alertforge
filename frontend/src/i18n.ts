import { createContext, useContext } from 'react'

export type Language = 'en' | 'ru'
export type Translate = (english: string, russian: string) => string

export function initialLanguage(): Language {
  if (import.meta.env.MODE === 'demo') {
    const language = new URLSearchParams(location.search).get('lang')
    if (language === 'en' || language === 'ru') return language
  }
  try {
    const saved = localStorage.getItem('language')
    if (saved === 'en' || saved === 'ru') return saved
  } catch {
    // Storage may be disabled.
  }
  return /^ru(?:-|$)/i.test(navigator.language) ? 'ru' : 'en'
}

export const LanguageContext = createContext<Language>('en')
const translations: Record<Language, Translate> = {
  en: english => english,
  ru: (_, russian) => russian,
}

export function useLanguage() {
  return useContext(LanguageContext)
}

export function useT() {
  return translations[useLanguage()]
}
