# svst lab: provd (provisioning server). Build context is the repo root, because provd
# reads the app's model catalog (internal/models); the root .dockerignore keeps the
# context to what it needs.
ARG GO_VERSION=1.27.5
FROM golang:${GO_VERSION}-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY internal/models ./internal/models
COPY lab/provd ./lab/provd
WORKDIR /src/lab/provd
RUN CGO_ENABLED=0 go build -trimpath -o /provd .

FROM alpine:3.22
COPY --from=build /provd /usr/local/bin/provd
COPY lab/provd/templates /lab/provd/templates
COPY lab/provd/devices.yaml /lab/provd/devices.yaml
WORKDIR /lab/provd
ENTRYPOINT ["provd", "serve"]
