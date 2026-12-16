package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"github.com/urfave/cli/v3"
)

func (c *client) addSettings(root *cli.Command) {
	file, fileErr := godotenv.Read(".env")
	source := func(name string) cli.ValueSourceChain {
		sources := cli.EnvVars(name)
		if value, ok := file[name]; ok {
			m := cli.NewMapSource(".env", map[any]any{name: value})
			sources.Append(cli.NewValueSourceChain(cli.NewMapValueSource(name, m)))
		}
		return sources
	}
	// Формат вывода нужен уже для ошибок разбора флагов.
	jsonSource := source("MEETINGS_JSON")
	raw, hasJSON := jsonSource.Lookup()
	jsonDefault, jsonErr := strconv.ParseBool(raw)
	root.Flags = []cli.Flag{
		&cli.StringFlag{Name: "url", Usage: "Адрес HTTP-сервера", Value: "http://127.0.0.1:8080", Sources: source("MEETINGS_URL"), Destination: &c.url},
		&cli.StringFlag{Name: "timeout", Usage: "Время ожидания HTTP-ответа", Value: "2m", Sources: source("MEETINGS_TIMEOUT")},
		&cli.StringFlag{Name: "upload-retries", Usage: "Число повторов загрузки при сетевой ошибке (от 0 до 10)", Value: "1", Sources: source("MEETINGS_UPLOAD_RETRIES")},
		&cli.BoolFlag{Name: "json", Usage: "Выводить результаты и ошибки в JSON [$MEETINGS_JSON]", Value: jsonDefault, Destination: &c.json},
		&cli.StringFlag{Name: "config", Usage: "Файл настроек JSON (url, timeout, upload_retries, json)", Sources: source("MEETINGS_CONFIG")},
	}
	root.Before = func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
		if fileErr != nil && !errors.Is(fileErr, fs.ErrNotExist) {
			return ctx, usage("Не удалось прочитать .env.")
		}
		if hasJSON && jsonErr != nil && !cmd.IsSet("json") {
			return ctx, usage("Укажите true или false в MEETINGS_JSON.")
		}
		return ctx, c.configure(cmd, hasJSON)
	}
}

func (c *client) configure(cmd *cli.Command, hasJSON bool) error {
	var cfg struct {
		URL           string `json:"url"`
		Timeout       string `json:"timeout"`
		UploadRetries *int   `json:"upload_retries"`
		JSON          bool   `json:"json"`
	}
	if path := cmd.String("config"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return usage("Не удалось прочитать файл --config.")
		}
		if json.Unmarshal(data, &cfg) != nil {
			return usage("Некорректный JSON в файле --config.")
		}
	}
	if !cmd.IsSet("json") && !hasJSON {
		c.json = cfg.JSON
	}
	if !cmd.IsSet("url") && cfg.URL != "" {
		c.url = cfg.URL
	}
	u, err := url.Parse(c.url)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return usage("Укажите адрес с http:// или https:// через --url или MEETINGS_URL.")
	}
	timeout := cmd.String("timeout")
	if !cmd.IsSet("timeout") && cfg.Timeout != "" {
		timeout = cfg.Timeout
	}
	c.http.Timeout, err = time.ParseDuration(timeout)
	if err != nil || c.http.Timeout <= 0 {
		return usage("Задайте положительный --timeout, например 30s.")
	}
	if !cmd.IsSet("upload-retries") && cfg.UploadRetries != nil {
		c.uploadRetries = *cfg.UploadRetries
	} else {
		c.uploadRetries, err = strconv.Atoi(cmd.String("upload-retries"))
	}
	if err != nil || c.uploadRetries < 0 || c.uploadRetries > 10 {
		return usage("Укажите целое число от 0 до 10 для --upload-retries.")
	}
	c.url = strings.TrimRight(c.url, "/")
	c.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return nil
}
