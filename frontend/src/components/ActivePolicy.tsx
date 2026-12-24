import { useQuery } from '@tanstack/react-query'
import { GitCompare, RefreshCw } from 'lucide-react'
import { Fragment, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { api, errorText, unwrap } from '../api'
import { useT } from '../i18n'
import { button, panel } from '../pages/shared'
import { CorrelationOverview, RoutingOverview } from './PolicyOverview'

export function ActivePolicy({ kind, children }: {
  kind: 'routing' | 'correlation'
  children: (document: string, overview: ReactNode) => ReactNode
}) {
  const t = useT()
  const request = useQuery({
    queryKey: ['active-policies'], gcTime: 0, retry: false,
    queryFn: async ({ signal }) => unwrap(await api.GET('/api/v1/policies', { signal })),
  })
  const data = request.data
  const document = data?.[kind]
  const overview = kind === 'routing'
    ? data?.routingOverview && <RoutingOverview policy={data.routingOverview} />
    : data?.correlationOverview && <CorrelationOverview policy={data.correlationOverview} />
  const compare = <Link to={`/rules?mode=${kind}`} className={button}>
    <GitCompare size={15} />{t('Edit and compare', 'Изменить и сравнить')}
  </Link>
  return <div className="space-y-3 text-sm">
    <header className="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 className="text-xl font-semibold tracking-tight">{kind === 'routing'
          ? t('Routing', 'Маршрутизация') : t('Correlation', 'Корреляция')}</h1>
        <p className="text-muted-foreground">{kind === 'routing'
          ? t('Inspect active routes and trace decisions on recorded data.', 'Проверьте действующие маршруты и проследите решения на записанных данных.')
          : t('See how active rules group firing alerts.', 'Посмотрите, как действующие правила объединяют активные алерты.')}</p>
      </div>
      <div className="flex flex-wrap gap-2">
        <button type="button" className={button} disabled={request.isFetching} onClick={() => void request.refetch()}>
          <RefreshCw size={14} className={request.isFetching ? 'motion-safe:animate-spin' : ''} />
          {t('Refresh policy', 'Обновить политику')}
        </button>
        {document && compare}
      </div>
    </header>
    {request.isPending ? <p role="status">{t('Loading active policy…', 'Загрузка действующей политики…')}</p>
      : request.error ? <p role="alert" className="text-destructive">
        {t('Could not load the active policy.', 'Не удалось загрузить действующую политику.')} {errorText(request.error, t)}
      </p>
      : !document ? <section className={`${panel} space-y-3 p-4`}>
        <p>{t('No active policy on this instance.', 'На этом инстансе нет действующей политики.')}</p>
        <Link className={button} to={`/rules?mode=${kind}`}>{t('Compare examples', 'Сравнить примеры')}</Link>
      </section>
      : <Fragment key={document}>{children(document, <>
        {overview}
        <details className="border-t text-xs">
          <summary className="cursor-pointer px-3 py-2 font-medium hover:bg-muted">{t('View YAML', 'Посмотреть YAML')}</summary>
          <pre className="max-h-80 overflow-auto bg-muted/50 p-3">{document}</pre>
        </details>
      </>)}</Fragment>}
  </div>
}
