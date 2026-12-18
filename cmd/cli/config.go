package main

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/urfave/cli/v3"
)

func (c *client) addSettings(root *cli.Command) {
	// Формат вывода нужен уже для ошибок разбора флагов.
	raw, hasJSON := os.LookupEnv("MEETINGS_JSON")
	jsonDefault, jsonErr := strconv.ParseBool(raw)
	root.Flags = []cli.Flag{
		&cli.StringFlag{Name: "url", Local: true, Usage: "Адрес HTTP-сервера", Value: "http://127.0.0.1:8080", Sources: cli.EnvVars("MEETINGS_URL"), Destination: &c.url},
		&cli.StringFlag{Name: "timeout", Local: true, Usage: "Время ожидания HTTP-ответа", Value: "2m", Sources: cli.EnvVars("MEETINGS_TIMEOUT")},
		&cli.StringFlag{Name: "upload-retries", Local: true, Usage: "Число повторов загрузки при сетевой ошибке (от 0 до 10)", Value: "1", Sources: cli.EnvVars("MEETINGS_UPLOAD_RETRIES")},
		&cli.BoolFlag{Name: "json", Local: true, Usage: "Выводить результаты и ошибки в JSON [$MEETINGS_JSON]", Value: jsonDefault, Destination: &c.json},
	}
	// Проверяем значения после разбора всех флагов, чтобы учесть --json в конце списка.
	root.Before = func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
		if hasJSON && jsonErr != nil && !cmd.IsSet("json") {
			return ctx, usage("Укажите true или false в MEETINGS_JSON.")
		}
		u, err := url.Parse(c.url)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || strings.ContainsAny(c.url, "?#") {
			return ctx, usage("Укажите адрес с http:// или https:// через --url или MEETINGS_URL.")
		}
		c.http.Timeout, err = time.ParseDuration(cmd.String("timeout"))
		if err != nil || c.http.Timeout <= 0 {
			return ctx, usage("Задайте положительный интервал через --timeout или MEETINGS_TIMEOUT, например 30s.")
		}
		c.uploadRetries, err = strconv.Atoi(cmd.String("upload-retries"))
		if err != nil || c.uploadRetries < 0 || c.uploadRetries > 10 {
			return ctx, usage("Укажите целое число от 0 до 10 через --upload-retries или MEETINGS_UPLOAD_RETRIES.")
		}
		c.url = strings.TrimRight(c.url, "/")
		c.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		return ctx, nil
	}
}
