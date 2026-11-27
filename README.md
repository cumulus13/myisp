# MyISP (Go)

Fetches IP and ISP details from `https://ipinfo.io/json`, prints formatted terminal output (highlighting `ISP` with white text on `#550000`), and sends a GNTP/1.0 notification to `127.0.0.1:23053`.

## Build & Run

```bash
go mod tidy
go build -o myisp .
./myisp
```

Optional: Place a `myisp.png` icon next to the compiled `myisp` binary (or in the current working directory) to attach it to the GNTP notification.
