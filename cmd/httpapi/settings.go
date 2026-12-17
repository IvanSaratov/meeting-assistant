package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"strconv"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/joho/godotenv"
)

func readEnv(path string) (func(string) string, error) {
	file, err := godotenv.Read(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("не удалось прочитать или разобрать .env")
	}
	return func(name string) string {
		if value, ok := os.LookupEnv(name); ok {
			return value
		}
		return file[name]
	}, nil
}

type serverSettings struct {
	Addr              string        `env:"HTTP_ADDR" envDefault:"127.0.0.1:8080"`
	HeaderTimeout     time.Duration `env:"HTTP_READ_HEADER_TIMEOUT" envDefault:"5s"`
	ShutdownTimeout   time.Duration `env:"HTTP_SHUTDOWN_TIMEOUT" envDefault:"5s"`
	ConnectTimeout    time.Duration `env:"DATABASE_CONNECT_TIMEOUT" envDefault:"5s"`
	MaxOpenConns      int           `env:"DATABASE_MAX_OPEN_CONNS" envDefault:"10"`
	RecordingMB       int64         `env:"RECORDING_MAX_MB" envDefault:"256"`
	DescriptionLength int           `env:"MEETING_DESCRIPTION_LENGTH" envDefault:"160"`
	Concurrency       int           `env:"WORKER_CONCURRENCY" envDefault:"1"`
	PollInterval      time.Duration `env:"WORKER_POLL_INTERVAL" envDefault:"1s"`
	WorkerShutdown    time.Duration `env:"WORKER_SHUTDOWN_TIMEOUT" envDefault:"5s"`
	CleanupTimeout    time.Duration `env:"WORKER_CLEANUP_TIMEOUT" envDefault:"1s"`
	SpeechTimeout     time.Duration `env:"SPEECH_TIMEOUT" envDefault:"30m"`
	LLMTimeout        time.Duration `env:"LLM_TIMEOUT" envDefault:"2m"`
	StatusPoll        time.Duration `env:"UI_STATUS_POLL_INTERVAL" envDefault:"1500ms"`
	ListPoll          time.Duration `env:"UI_LIST_POLL_INTERVAL" envDefault:"4s"`
}

func parseSettings(get func(string) string, dst any) error {
	fields, err := env.GetFieldParams(dst)
	if err != nil {
		return err
	}
	values := make(map[string]string, len(fields))
	for _, field := range fields {
		values[field.Key] = get(field.Key)
	}
	err = env.ParseWithOptions(dst, env.Options{
		Environment: values,
		FuncMap: map[reflect.Type]env.ParserFunc{
			reflect.TypeFor[int]():           positive(strconv.Atoi),
			reflect.TypeFor[time.Duration](): positive(time.ParseDuration),
		},
	})
	// Встроенные парсеры могут включить исходное значение в ошибку.
	if parse, ok := errors.AsType[env.ParseError](err); ok {
		field, _ := reflect.TypeOf(dst).Elem().FieldByName(parse.Name)
		name := field.Tag.Get("env")
		switch parse.Type {
		case reflect.TypeFor[int]():
			return fmt.Errorf("для %s укажите положительное целое число", name)
		case reflect.TypeFor[time.Duration]():
			return fmt.Errorf("для %s укажите положительную длительность, например 5s", name)
		}
		return fmt.Errorf("проверьте значение %s", name)
	}
	if err != nil {
		return errors.New("не удалось разобрать настройки сервера")
	}
	return nil
}

func positive[T int | time.Duration](parse func(string) (T, error)) env.ParserFunc {
	return func(value string) (any, error) {
		n, err := parse(value)
		if err != nil || n <= 0 {
			return nil, strconv.ErrRange
		}
		return n, nil
	}
}
