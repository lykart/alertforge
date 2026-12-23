FROM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /alertforge ./cmd/alertforge

FROM scratch
COPY --from=build /alertforge /alertforge
COPY configs/container.yaml /alertforge.yaml
USER 65532:65532
EXPOSE 9093
ENTRYPOINT ["/alertforge"]
CMD ["serve"]
