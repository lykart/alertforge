import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createRoot } from 'react-dom/client'
import { BrowserRouter } from 'react-router-dom'
import { App } from './App'
import { loadAccess } from './api'
import './index.css'

const client = new QueryClient({
  defaultOptions: { queries: { retry: false, staleTime: 10_000 } },
})

const root = createRoot(document.getElementById('root')!)
void loadAccess().catch(() => undefined).then(() => root.render(
  <BrowserRouter basename="/ui">
    <QueryClientProvider client={client}>
      <App />
    </QueryClientProvider>
  </BrowserRouter>,
))
