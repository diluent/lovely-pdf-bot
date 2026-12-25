FROM golang:1.26-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /lovely-pdf-bot .

# distroless/static ships CA certificates (needed for the Telegram API) and runs as non-root.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /lovely-pdf-bot /lovely-pdf-bot
ENTRYPOINT ["/lovely-pdf-bot"]
