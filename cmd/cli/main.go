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
		OnUsageError: func(context.Context, *cli.Command, error, bool) error {
			return usage("Проверьте параметры команды. Общие флаги укажите перед командой. Справка — meetings --help.")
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
			{Name: "status", ArgsUsage: "<id>", Usage: "Показать состояние встречи и обеих операций", Action: meetingAction(c.status)},
			{Name: "get", ArgsUsage: "<id>", Usage: "Получить расшифровку целиком", Action: meetingAction(c.readText)},
			{Name: "summary", ArgsUsage: "<id>", Usage: "Получить готовую выжимку", Action: meetingAction(c.readText)},
			{Name: "transcribe", ArgsUsage: "<id>", Usage: "Запустить расшифровку", Action: meetingAction(c.process)},
			{Name: "summarize", ArgsUsage: "<id>", Usage: "Подготовить выжимку по расшифровке", Action: meetingAction(c.process)},
			{Name: "retry", ArgsUsage: "<id> <transcribe|summarize>", Usage: "Повторить операцию после ошибки", Action: meetingAction(c.process)},
		},
	}
	c.addSettings(cmd)
	err := cmd.Run(ctx, args)
	if err == nil {
		return 0
	}
	failure, ok := errors.AsType[*cliError](err)
	if !ok {
		if _, ok := errors.AsType[cli.ExitCoder](err); ok {
			failure = usage("Неизвестная команда. Список команд — meetings --help.")
		} else {
			failure = &cliError{Code: "error", Message: "Не удалось вывести результат."}
		}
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

func usage(message string) *cliError {
	return &cliError{Code: "usage", Message: message}
}

func meetingAction(run func(context.Context, int64, string) error) cli.ActionFunc {
	return func(ctx context.Context, cmd *cli.Command) error {
		path, count := cmd.Name, 1
		switch cmd.Name {
		case "get":
			path = "transcript"
		case "retry":
			op := cmd.Args().Get(1)
			if op != "transcribe" && op != "summarize" {
				return usage("Использование — meetings retry <id> <transcribe|summarize>")
			}
			path, count = op+"/retry", 2
		}
		id, err := strconv.ParseInt(cmd.Args().First(), 10, 64)
		if err != nil || id <= 0 || cmd.NArg() != count {
			return usage("Использование — meetings " + cmd.Name + " " + cmd.ArgsUsage + ". ID должен быть положительным целым числом.")
		}
		return run(ctx, id, fmt.Sprintf("/meetings/%d/%s", id, path))
	}
}
