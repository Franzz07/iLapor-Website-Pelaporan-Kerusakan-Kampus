# Stage 1: Install dependencies with layer caching
FROM node:20.18-alpine AS deps

WORKDIR /app

COPY package.json package-lock.json* ./
RUN npm install

# Stage 2: Build Next.js application (standalone output)
FROM node:20.18-alpine AS builder

WORKDIR /app

COPY --from=deps /app/node_modules ./node_modules
COPY . .

ARG INTERNAL_API_URL=http://api:8080
ARG API_PROXY_TIMEOUT_MS=60000
ENV INTERNAL_API_URL=${INTERNAL_API_URL}
ENV API_PROXY_TIMEOUT_MS=${API_PROXY_TIMEOUT_MS}
ENV NEXT_TELEMETRY_DISABLED=1

RUN npm run build

# Stage 3: Minimal production runner as non-root user
FROM node:20.18-alpine AS runner

WORKDIR /app

ENV NODE_ENV=production
ENV NEXT_TELEMETRY_DISABLED=1
ENV PORT=3000
ENV HOSTNAME="0.0.0.0"

RUN addgroup --system --gid 1001 nodejs && \
    adduser --system --uid 1001 nextjs

COPY --from=builder /app/public ./public
COPY --from=builder --chown=nextjs:nodejs /app/.next/standalone ./
COPY --from=builder --chown=nextjs:nodejs /app/.next/static ./.next/static
COPY --from=builder --chown=nextjs:nodejs /app/trusted-proxy-preload.cjs ./trusted-proxy-preload.cjs

USER nextjs

EXPOSE 3000

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget --no-verbose --tries=1 --spider http://127.0.0.1:3000/api/v1/healthz || exit 1

CMD ["node", "--require", "./trusted-proxy-preload.cjs", "server.js"]
