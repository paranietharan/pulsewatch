# PulseWatch Web

Next.js dashboard for [PulseWatch](../README.md), providing authentication, monitor management, latency/heartbeat history, incident tracking, and alert channel configuration.

## Environment

Copy the sample environment file when running standalone outside Docker Compose:

```bash
cp .env.example .env.local
```

| Variable | Description | Default |
| --- | --- | --- |
| `NEXT_PUBLIC_API_BASE_URL` | Browser-accessible PulseWatch API base URL | `http://localhost:8080` |
| `INTERNAL_API_URL` | Optional server-side API URL for Next.js rewrites | `http://localhost:8080` |

## Development & Verification

```bash
npm ci
npm run dev
```

Run tests, typechecks, and production build:

```bash
node --test tests/*.test.mjs
npx --no-install tsc --noEmit
npm run build
```
