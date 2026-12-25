# lovely-pdf-bot

Telegram bot that collects images and packs them into a PDF — one image per A4 page (portrait or landscape), scaled to fit with aspect ratio preserved. It also converts text PDFs to FB2 e-books.

## Usage

1. Send images one by one
2. `/done` — get the PDF
3. `/cancel` — clear the queue
4. `/orientation` — toggle portrait/landscape pages (or `/orientation portrait` / `/orientation landscape`)
5. `/lang` — toggle between Russian and English (or `/lang ru` / `/lang en`)

The initial language follows the user's Telegram client language (Russian for `ru`, English otherwise).

### PDF to FB2

Send a PDF as a file (up to 20 MB, the Telegram limit for bots) and the bot replies with an `.fb2`. Chapters, paragraphs, bold/italic text, illustrations and the cover are rebuilt from the page layout; running headers, footers and page numbers are removed.

Structure is guessed from fonts and positions, so complex layouts (tables, formulas, footnotes) come out as plain text. Scans without a text layer are not supported.

## Run

Requires Go 1.26.7 or newer (older toolchains download it automatically).

```bash
# fill in your token
echo "TELEGRAM_BOT_TOKEN=your_token_here" > .env

go run .
```

## Build

```bash
go build -o lovely-pdf-bot .

./lovely-pdf-bot
```

Cross-compile for Linux:

```bash
GOOS=linux GOARCH=amd64 go build -o lovely-pdf-bot .
```

## Docker

```bash
docker build -t lovely-pdf-bot .

docker run -d --name lovely-pdf-bot --restart unless-stopped --env-file .env lovely-pdf-bot
```

`.env` is not copied into the image — pass the token at runtime via `--env-file` or `-e TELEGRAM_BOT_TOKEN=...`.

## Stack

- [go-telegram-bot-api](https://github.com/go-telegram-bot-api/telegram-bot-api)
- [gofpdf](https://github.com/jung-kurt/gofpdf)
- [go-pdfium](https://github.com/klippa-app/go-pdfium) — PDFium as WebAssembly, no cgo
