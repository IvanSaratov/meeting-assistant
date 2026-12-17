package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/urfave/cli/v3"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	c := &client{out: stdout}
	cmd := &cli.Command{
		Name: "meetings", Usage: "Записи встреч, расшифровки и выжимки",
		Writer: stdout, ErrWriter: stderr,
		OnUsageError: func(_ context.Context, _ *cli.Command, err error, _ bool) error {
			return usage("Проверьте параметры команды. " + err.Error())
		},
		ExitErrHandler: func(context.Context, *cli.Command, error) {},
		Action: func(_ context.Context, cmd *cli.Command) error {
			if cmd.NArg() != 0 {
				return usage(fmt.Sprintf("Неизвестная команда %q. Список команд — meetings --help.", cmd.Args().First()))
			}
			return cli.ShowRootCommandHelp(cmd)
		},
		Commands: []*cli.Command{
			{Name: "list", Usage: "Показать список встреч", Action: c.list},
			{
				Name: "load", ArgsUsage: "<path>", Usage: "Загрузить запись без запуска обработки",
				Flags:  []cli.Flag{&cli.StringFlag{Name: "key", Usage: "Ключ для повторной отправки той же записи"}},
				Action: c.load,
			},
			{Name: "status", ArgsUsage: "<id>", Usage: "Показать состояние встречи и обеих операций", Action: c.status},
			{Name: "get", ArgsUsage: "<id>", Usage: "Получить расшифровку целиком", Action: c.readText},
			{Name: "summary", ArgsUsage: "<id>", Usage: "Получить готовую выжимку", Action: c.readText},
			{Name: "transcribe", ArgsUsage: "<id>", Usage: "Запустить расшифровку", Action: c.process},
			{Name: "summarize", ArgsUsage: "<id>", Usage: "Подготовить выжимку по расшифровке", Action: c.process},
			{Name: "retry", ArgsUsage: "<id> <transcribe|summarize>", Usage: "Повторить операцию после ошибки", Action: c.process},
		},
	}
	c.addSettings(cmd)
	err := cmd.Run(ctx, args)
	if err == nil {
		return 0
	}
	var failure *cliError
	if !errors.As(err, &failure) {
		failure = &cliError{Code: "error", Message: err.Error()}
	}
	if c.json {
		_ = json.NewEncoder(stderr).Encode(failure)
	} else {
		fmt.Fprintln(stderr, failure)
		if failure.Key != "" {
			fmt.Fprintf(stderr, "Ключ загрузки для --key: %s\n", failure.Key)
		}
	}
	if failure.Code == "usage" {
		return 2
	}
	return 1
}

func usage(message string) error {
	return &cliError{Code: "usage", Message: message}
}

func meetingID(cmd *cli.Command, count int) (int64, error) {
	id, err := strconv.ParseInt(cmd.Args().First(), 10, 64)
	if cmd.NArg() != count || err != nil || id <= 0 {
		return 0, usage("Использование — meetings " + cmd.Name + " " + cmd.ArgsUsage + ". ID должен быть положительным целым числом.")
	}
	return id, nil
}
