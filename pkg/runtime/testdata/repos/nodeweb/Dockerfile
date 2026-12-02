FROM nginx:alpine
ENV NODE_OPTIONS=--max-old-space-size=4096
HEALTHCHECK CMD wget -qO- http://localhost:80/healthz || exit 1
