# Stage 1: Build stateless Guest UI bundle
FROM node:26-alpine AS frontend-build
WORKDIR /src/frontend

COPY frontend/package.json frontend/yarn.lock ./
RUN yarn install --frozen-lockfile

COPY frontend/ ./
RUN yarn build

# Stage 2: Compile Fastify TypeScript server
FROM node:26-alpine AS server-build
WORKDIR /src

COPY package.json yarn.lock ./
RUN yarn install --frozen-lockfile

COPY tsconfig.json ./
COPY src/ ./src/
RUN yarn build

# Stage 3: Minimal non-root production runtime
FROM node:26-alpine AS runtime
ENV NODE_ENV=production
WORKDIR /app

COPY package.json yarn.lock ./
RUN yarn install --frozen-lockfile --production

COPY --from=server-build --chown=node:node /src/dist /app/dist
COPY --from=frontend-build --chown=node:node /src/dist/public /app/dist/public

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
  CMD node -e "fetch('http://127.0.0.1:8080/guest-api/health').then((r)=>process.exit(r.ok?0:1)).catch(()=>process.exit(1))"

USER node
CMD ["node", "dist/index.js"]
