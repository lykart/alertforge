import { defineConfig } from 'astro/config';

const segments = (process.env.BASE_PATH ?? 'alertforge').split('/').filter(Boolean);

export default defineConfig({
  base: `/${segments.join('/')}`,
  trailingSlash: 'always',
  vite: { server: { fs: { allow: ['.', '../docs/images', '../frontend/public/mark.svg'] } } },
});
