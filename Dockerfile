FROM node:24-alpine AS frontend
WORKDIR /src
COPY frontend/package*.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

FROM golang:1.27.5-alpine AS build
WORKDIR /src
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/cmd ./cmd
COPY backend/internal ./internal
COPY --from=frontend /src/dist ./internal/httpapi/web/dist
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /alertforge ./cmd/alertforge
RUN mkdir -p /rootfs && mkdir -m 0700 /rootfs/data

FROM scratch
ARG VERSION=dev
LABEL org.opencontainers.image.title="AlertForge" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.source="https://github.com/lykart/alertforge"
COPY --from=build /alertforge /alertforge
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build --chown=65532:65532 /rootfs/ /
COPY deploy/compose/configs/container.yaml /alertforge.yaml
USER 65532:65532
EXPOSE 9093
ENTRYPOINT ["/alertforge"]
CMD ["serve"]
