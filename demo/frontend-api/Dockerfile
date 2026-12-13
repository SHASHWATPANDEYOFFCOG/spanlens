# Demo shop frontend API (Node.js). Build context: demo/frontend-api.
FROM node:24.24.0-alpine3.25
ENV NODE_ENV=production
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci --omit=dev
COPY instrumentation.cjs server.cjs ./
USER node
EXPOSE 9001
CMD ["node", "--require", "./instrumentation.cjs", "server.cjs"]
