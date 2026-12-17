package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/fatih/color"
)

const (
	ipInfoURL       = "https://ipinfo.io/json"
	appName         = "MyISP"
	eventName       = "info"
	gntpServer      = "127.0.0.1:23053"
	softwareName    = "myisp-go"
	softwareVersion = "1.0.0"
)

type FieldEntry struct {
	Key   string
	Value string
}

type gntpResource struct {
	Identifier string
	Data       []byte
}

func randomID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func fetchIPInfoOnce(url string, timeout time.Duration) (map[string]string, error) {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if network == "tcp" {
				if conn, err := dialer.DialContext(ctx, "tcp4", addr); err == nil {
					return conn, nil
				}
			}
			return dialer.DialContext(ctx, network, addr)
		},
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		ForceAttemptHTTP2:     true,
		Proxy:                 http.ProxyFromEnvironment,
	}

	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
	}

	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}

	out := make(map[string]string, len(raw))
	for k, v := range raw {
		if v == nil {
			continue
		}
		switch val := v.(type) {
		case string:
			out[k] = val
		default:
			out[k] = fmt.Sprintf("%v", val)
		}
	}
	return out, nil
}

func fetchIPInfo(url string) (map[string]string, error) {
	done := make(chan struct{})
	spinnerDone := make(chan struct{})

	go func() {
		defer close(spinnerDone)
		frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
		i := 0
		for {
			select {
			case <-done:
				fmt.Fprintf(os.Stderr, "\r\033[K")
				return
			default:
				fmt.Fprintf(os.Stderr, "\r%s Fetching %s...", frames[i%len(frames)], url)
				i++
				time.Sleep(80 * time.Millisecond)
			}
		}
	}()

	var (
		data map[string]string
		err  error
	)
	const maxAttempts = 3
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		data, err = fetchIPInfoOnce(url, 20*time.Second)
		if err == nil {
			break
		}
		if attempt < maxAttempts {
			time.Sleep(500 * time.Millisecond)
		}
	}

	close(done)
	<-spinnerDone

	if err != nil {
		return nil, err
	}
	return data, nil
}

func resolveIconPath() string {
	candidates := []string{}

	if exePath, err := os.Executable(); err == nil {
		if realPath, err := filepath.EvalSymlinks(exePath); err == nil {
			candidates = append(candidates, filepath.Join(filepath.Dir(realPath), "myisp.png"))
		} else {
			candidates = append(candidates, filepath.Join(filepath.Dir(exePath), "myisp.png"))
		}
	}

	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(cwd, "myisp.png"))
	}

	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 {
			return p
		}
	}
	return ""
}

func orNA(m map[string]string, key string) string {
	if m == nil {
		return "N/A"
	}
	val, ok := m[key]
	if !ok || strings.TrimSpace(val) == "" {
		return "N/A"
	}
	return val
}

type GNTPPublisher struct {
	Addr      string
	AppName   string
	EventName string
	IconPath  string
	Hostname  string
}

func NewGNTPPublisher(addr, app, event, iconPath string) *GNTPPublisher {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		host = "localhost"
	}
	return &GNTPPublisher{
		Addr:      addr,
		AppName:   app,
		EventName: event,
		IconPath:  iconPath,
		Hostname:  host,
	}
}

func (p *GNTPPublisher) loadIcon() *gntpResource {
	if p.IconPath == "" {
		return nil
	}
	data, err := os.ReadFile(p.IconPath)
	if err != nil || len(data) == 0 {
		return nil
	}
	return &gntpResource{
		Identifier: "myisp-icon",
		Data:       data,
	}
}

func (p *GNTPPublisher) writeCommonOriginHeaders(buf *bytes.Buffer) {
	buf.WriteString(fmt.Sprintf("Origin-Machine-Name: %s\r\n", p.Hostname))
	buf.WriteString(fmt.Sprintf("Origin-Software-Name: %s (%s/%s)\r\n", softwareName, runtime.GOOS, runtime.GOARCH))
	buf.WriteString(fmt.Sprintf("Origin-Software-Version: %s\r\n", softwareVersion))
}

func writeGNTPBinaryResource(buf *bytes.Buffer, res *gntpResource) {
	buf.WriteString("Identifier: " + res.Identifier + "\r\n")
	buf.WriteString(fmt.Sprintf("Length: %d\r\n", len(res.Data)))
	buf.WriteString("\r\n")
	buf.Write(res.Data)
	buf.WriteString("\r\n\r\n")
}

func (p *GNTPPublisher) Register() error {
	icon := p.loadIcon()

	var buf bytes.Buffer
	buf.WriteString("GNTP/1.0 REGISTER NONE\r\n")
	buf.WriteString(fmt.Sprintf("Application-Name: %s\r\n", p.AppName))
	if icon != nil {
		buf.WriteString(fmt.Sprintf("Application-Icon: x-gntp-resource://%s\r\n", icon.Identifier))
	}
	p.writeCommonOriginHeaders(&buf)
	buf.WriteString("Notifications-Count: 1\r\n")
	buf.WriteString("\r\n")

	buf.WriteString(fmt.Sprintf("Notification-Name: %s\r\n", p.EventName))
	buf.WriteString("Notification-Display-Name: Info\r\n")
	buf.WriteString("Notification-Enabled: True\r\n")
	if icon != nil {
		buf.WriteString(fmt.Sprintf("Notification-Icon: x-gntp-resource://%s\r\n", icon.Identifier))
	}
	buf.WriteString("\r\n")

	if icon != nil {
		writeGNTPBinaryResource(&buf, icon)
	}

	return p.sendAndCheckOK(buf.Bytes())
}

func (p *GNTPPublisher) Publish(title, text string) error {
	icon := p.loadIcon()

	cleanText := strings.TrimRight(text, "\r\n")
	lfText := strings.ReplaceAll(cleanText, "\r\n", "\n")
	lfText = strings.ReplaceAll(lfText, "\r", "\n")
	foldedText := strings.ReplaceAll(lfText, "\n", "\r\n\t")

	var buf bytes.Buffer
	buf.WriteString("GNTP/1.0 NOTIFY NONE\r\n")
	buf.WriteString(fmt.Sprintf("Application-Name: %s\r\n", p.AppName))
	buf.WriteString(fmt.Sprintf("Notification-Name: %s\r\n", p.EventName))
	buf.WriteString(fmt.Sprintf("Notification-ID: %s\r\n", randomID()))
	buf.WriteString(fmt.Sprintf("Notification-Title: %s\r\n", title))
	buf.WriteString(fmt.Sprintf("Notification-Text: %s\r\n", foldedText))
	buf.WriteString("Notification-Sticky: False\r\n")
	buf.WriteString("Notification-Priority: 0\r\n")
	if icon != nil {
		buf.WriteString(fmt.Sprintf("Notification-Icon: x-gntp-resource://%s\r\n", icon.Identifier))
	}
	p.writeCommonOriginHeaders(&buf)
	buf.WriteString("\r\n")

	if icon != nil {
		writeGNTPBinaryResource(&buf, icon)
	}

	return p.sendAndCheckOK(buf.Bytes())
}

func (p *GNTPPublisher) sendAndCheckOK(payload []byte) error {
	conn, err := net.DialTimeout("tcp", p.Addr, 3*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

	if _, err := conn.Write(payload); err != nil {
		return err
	}

	reader := bufio.NewReader(conn)
	statusLine, err := reader.ReadString('\n')
	if err != nil {
		return err
	}
	statusLine = strings.TrimSpace(statusLine)

	if !strings.Contains(statusLine, "-OK") {
		return errors.New("GNTP response not OK: " + statusLine)
	}
	return nil
}

// Mirrors: console.print("[white on red]ERROR[/] [#FFFF00]send notification[/]: [white on blue]{e}[/]")
func printRichError(action string, err error) {
	errBadge := color.New(color.FgWhite, color.BgRed).Sprint("ERROR")
	label := fmt.Sprintf("\x1b[38;2;255;255;0m%s\x1b[0m", action)
	detail := color.New(color.FgWhite, color.BgBlue).Sprint(err.Error())
	fmt.Printf("%s %s: %s\n", errBadge, label, detail)
}

// Mirrors: [white on #550000]{value}[/]
func printISPValue(key, value string) {
	ispHighlight := fmt.Sprintf("\x1b[97;48;2;85;0;0m%s\x1b[0m", value)
	fmt.Printf("%s: %s\n", key, ispHighlight)
}

func main() {
	color.NoColor = false

	r, err := fetchIPInfo(ipInfoURL)
	if err != nil {
		printRichError("fetch ipinfo", err)
		return
	}

	icon := resolveIconPath()
	p := NewGNTPPublisher(gntpServer, appName, eventName, icon)

	if err := p.Register(); err != nil {
		printRichError("register notification", err)
	}

	ipInfo := []FieldEntry{
		{Key: "IP Address", Value: orNA(r, "ip")},
		{Key: "City", Value: orNA(r, "city")},
		{Key: "Region", Value: orNA(r, "region")},
		{Key: "Country", Value: orNA(r, "country")},
		{Key: "Location", Value: orNA(r, "loc")},
		{Key: "ISP", Value: orNA(r, "org")},
		{Key: "Postal Code", Value: orNA(r, "postal")},
		{Key: "Timezone", Value: orNA(r, "timezone")},
	}

	var messageBuilder strings.Builder
	for _, entry := range ipInfo {
		messageBuilder.WriteString(fmt.Sprintf("%s: %s\n", entry.Key, entry.Value))
		if entry.Key == "ISP" {
			printISPValue(entry.Key, entry.Value)
		} else {
			fmt.Printf("%s: %s\n", entry.Key, entry.Value)
		}
	}

	message := messageBuilder.String()

	if err := p.Publish(appName, message); err != nil {
		printRichError("send notification", err)
	}
}
