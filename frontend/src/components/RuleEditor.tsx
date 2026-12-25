import { defaultKeymap, history, historyKeymap, indentWithTab } from '@codemirror/commands'
import { yaml } from '@codemirror/lang-yaml'
import { HighlightStyle, syntaxHighlighting } from '@codemirror/language'
import { Compartment, EditorState, Transaction } from '@codemirror/state'
import { EditorView, keymap, lineNumbers } from '@codemirror/view'
import { tags } from '@lezer/highlight'
import { useEffectEvent, useLayoutEffect, useRef } from 'react'
import { useT } from '../i18n'

type RuleEditorProps = {
  label: string
  value: string
  onChange: (value: string) => void
  disabled?: boolean
}

const theme = EditorView.theme({
  '&': { height: '18.5rem', backgroundColor: 'var(--card)', color: 'var(--foreground)' },
  '&.cm-focused': { outline: '2px solid var(--ring)', outlineOffset: '-2px' },
  '.cm-scroller': {
    fontFamily: '"JetBrains Mono Variable", ui-monospace, monospace',
    fontSize: '0.8125rem',
    lineHeight: '1.6',
    overflow: 'auto',
  },
  '.cm-content': { minWidth: '0', padding: '0.5rem 0', caretColor: 'var(--foreground)' },
  '.cm-line': { padding: '0 0.625rem' },
  '.cm-gutters': {
    backgroundColor: 'var(--background)',
    color: 'var(--muted-foreground)',
    borderRight: '1px solid var(--border)',
  },
  '.cm-lineNumbers .cm-gutterElement': { padding: '0 0.5rem' },
})

const highlighting = HighlightStyle.define([
  { tag: tags.propertyName, color: 'var(--accent-foreground)', fontWeight: '600' },
  { tag: [tags.bool, tags.number, tags.null], color: 'var(--primary)' },
  { tag: tags.string, color: 'light-dark(#116754, #82d9be)' },
  { tag: tags.comment, color: 'var(--muted-foreground)', fontStyle: 'italic' },
  { tag: tags.punctuation, color: 'var(--muted-foreground)' },
])

const access = new Compartment()

export function RuleEditor({ label, value, onChange, disabled = false }: RuleEditorProps) {
  const t = useT()
  const description = t('Press Escape then Tab to leave the editor.', 'Чтобы выйти из редактора, нажмите Escape, затем Tab.')
  const host = useRef<HTMLDivElement>(null)
  const editor = useRef<EditorView | null>(null)
  const change = useEffectEvent(onChange)

  useLayoutEffect(() => {
    const view = new EditorView({
      parent: host.current!,
      extensions: [
        yaml(),
        syntaxHighlighting(highlighting),
        theme,
        lineNumbers(),
        EditorView.lineWrapping,
        history(),
        keymap.of([indentWithTab, ...defaultKeymap, ...historyKeymap]),
        access.of([]),
        EditorView.updateListener.of(update => {
          if (update.docChanged && !update.transactions.some(tr => tr.annotation(Transaction.remote))) {
            change(update.state.doc.toString())
          }
        }),
      ],
    })
    editor.current = view
    return () => {
      view.destroy()
      editor.current = null
    }
  }, [])

  useLayoutEffect(() => {
    editor.current?.dispatch({
      effects: access.reconfigure([
        EditorState.readOnly.of(disabled),
        EditorView.editable.of(!disabled),
        EditorView.contentAttributes.of({
          'aria-label': label,
          'aria-disabled': String(disabled),
          'aria-description': description,
        }),
      ]),
    })
  }, [label, disabled, description])

  useLayoutEffect(() => {
    const view = editor.current
    if (!view || view.state.doc.toString() === value) return
    view.dispatch({
      changes: { from: 0, to: view.state.doc.length, insert: value },
      annotations: [Transaction.remote.of(true), Transaction.addToHistory.of(false)],
    })
  }, [value])

  return <div ref={host} className="rule-editor min-w-0 max-w-full" />
}
