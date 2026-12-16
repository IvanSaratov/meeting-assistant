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

func (c *client) flags() ([]cli.Flag, error) {
	file, err := godotenv.Read(".env")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, usage("Не удалось прочитать .env.")
	}
	source := func(name string) cli.ValueSourceChain {
		sources := cli.EnvVars(name)
		if value, ok := file[name]; ok {
			m := cli.NewMapSource(".env", map[any]any{name: value})
			sources.Append(cli.NewValueSourceChain(cli.NewMapValueSource(name, m)))
		}
		return sources
	}
	c.jsonSource = source("MEETINGS_JSON")
	// Формат нужен и для ошибок, возникающих до вызова configure.
	raw, _ := c.jsonSource.Lookup()
	jsonDefault, _ := strconv.ParseBool(raw)
	return []cli.Flag{
		&cli.StringFlag{Name: "url", Usage: "Адрес HTTP-сервера", Value: "http://127.0.0.1:8080", Sources: source("MEETINGS_URL"), Destination: &c.url},
		&cli.StringFlag{Name: "timeout", Usage: "Время ожидания HTTP-ответа", Value: "2m", Sources: source("MEETINGS_TIMEOUT")},
		&cli.BoolFlag{Name: "json", Usage: "Выводить результаты и ошибки в JSON [$MEETINGS_JSON]", Value: jsonDefault, Destination: &c.json},
		&cli.StringFlag{Name: "config", Usage: "Файл настроек JSON (url, timeout, json)", Sources: source("MEETINGS_CONFIG")},
	}, nil
}

func (c *client) configure(ctx context.Context, cmd *cli.Command) (context.Context, error) {
	var cfg struct {
		URL     string `json:"url"`
		Timeout string `json:"timeout"`
		JSON    bool   `json:"json"`
	}
	if path := cmd.String("config"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return ctx, usage("Не удалось прочитать файл --config.")
		}
		if json.Unmarshal(data, &cfg) != nil {
			return ctx, usage("Некорректный JSON в файле --config.")
		}
	}
	// Проверяем значения после разбора флагов самой команды.
	if !cmd.IsSet("json") {
		if v, ok := c.jsonSource.Lookup(); !ok {
			c.json = cfg.JSON
		} else if _, err := strconv.ParseBool(v); err != nil {
			return ctx, usage("Укажите true или false в MEETINGS_JSON.")
		}
	}
	if !cmd.IsSet("url") && cfg.URL != "" {
		c.url = cfg.URL
	}
	u, err := url.Parse(c.url)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return ctx, usage("Укажите адрес с http:// или https:// через --url или MEETINGS_URL.")
	}
	timeout := cmd.String("timeout")
	if !cmd.IsSet("timeout") && cfg.Timeout != "" {
		timeout = cfg.Timeout
	}
	c.http.Timeout, err = time.ParseDuration(timeout)
	if err != nil || c.http.Timeout <= 0 {
		return ctx, usage("Задайте положительный --timeout, например 30s.")
	}
	c.url = strings.TrimRight(c.url, "/")
	c.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return ctx, nil
}
