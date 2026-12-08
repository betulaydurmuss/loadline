FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/loadline ./cmd/loadline

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/loadline /usr/local/bin/loadline
USER nonroot:nonroot
EXPOSE 8749
ENTRYPOINT ["/usr/local/bin/loadline"]
CMD ["serve", "-demo", "-addr", "0.0.0.0:8749", "-listen-any"]
