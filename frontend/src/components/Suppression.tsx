import { useQuery } from '@tanstack/react-query'
import { BellOff } from 'lucide-react'
import { api, unwrap } from '../api'

export function useSuppression() {
  return useQuery({
    queryKey: ['suppression'],
    queryFn: async ({ signal }) => unwrap(await api.GET('/api/v1/suppression', { signal })),
    staleTime: 5000,
  })
}

export function Muted({ id, detail }: { id: string; detail?: boolean }) {
  const reasons = useSuppression().data?.muted[id]
  if (!reasons?.length) return null
  const text = reasons.join(' · ')
  return <span title={text} className="inline-flex items-center gap-1 text-xs font-medium text-amber-700 dark:text-amber-300">
    <BellOff size={13} className="shrink-0" />
    <span className="wrap-anywhere">Muted{detail && ` · ${text}`}</span>
  </span>
}
