# Shared build base with pinned Yarn 1.x (node:26-alpine no longer bundles yarn)
FROM node:26-alpine AS yarn-base
RUN npm install -g yarn@1.22.22

# Stage 1: Build stateless Guest UI bundle
FROM yarn-base AS frontend-build
WORKDIR /src/frontend

COPY frontend/package.json frontend/yarn.lock ./
RUN yarn install --frozen-lockfile

COPY src/shared/ /src/src/shared/
COPY frontend/ ./
RUN yarn build

# Stage 2: Compile Fastify TypeScript server
FROM yarn-base AS server-build
WORKDIR /src

COPY package.json yarn.lock ./
RUN yarn install --frozen-lockfile

COPY tsconfig.json tsconfig.build.json ./
COPY src/ ./src/
RUN yarn build
RUN yarn install --frozen-lockfile --production --ignore-scripts

# Stage 3: Minimal non-root production runtime
FROM node:26-alpine AS runtime
ENV NODE_ENV=production
WORKDIR /app

COPY package.json ./
COPY --from=server-build --chown=node:node /src/node_modules /app/node_modules

COPY --from=server-build --chown=node:node /src/dist /app/dist
COPY --from=frontend-build --chown=node:node /src/dist/public /app/dist/public

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
  CMD node -e "fetch('http://127.0.0.1:8080/guest-api/health').then((r)=>process.exit(r.ok?0:1)).catch(()=>process.exit(1))"

USER node
CMD ["node", "dist/index.js"]
