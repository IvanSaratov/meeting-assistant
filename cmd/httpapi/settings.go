package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

// Только эти настройки доступны через JSON и флаги. Ключи и пароли
// читаем из окружения и .env, не экспортируя содержимое файла.
var serverOptions = map[string]string{
	"http_addr":                  "Адрес HTTP-сервера",
	"http_read_header_timeout":   "Время чтения заголовков запроса",
	"http_shutdown_timeout":      "Время на остановку HTTP-сервера",
	"log_level":                  "Уровень журнала (debug, info, warn, error)",
	"database_url":               "URL PostgreSQL без пароля",
	"database_connect_timeout":   "Время подключения к PostgreSQL",
	"database_max_open_conns":    "Максимум открытых соединений с PostgreSQL",
	"recording_max_mb":           "Максимальный размер записи в МиБ",
	"recording_temp_dir":         "Каталог временных файлов",
	"meeting_description_length": "Длина описания встречи в списке в символах",
	"worker_concurrency":         "Максимум одновременных задач",
	"worker_poll_interval":       "Пауза между проверками пустой очереди",
	"worker_shutdown_timeout":    "Время на завершение активных задач",
	"worker_cleanup_timeout":     "Время на отметку прерванных задач при остановке",
	"file_store":                 "Хранилище файлов (postgres, disk, s3)",
	"file_store_dir":             "Каталог для файлов на диске",
	"s3_bucket":                  "Бакет S3",
	"s3_region":                  "Регион S3",
	"s3_endpoint":                "Адрес сервиса S3",
	"s3_use_path_style":          "Указывать бакет в пути запроса S3",
	"speech_provider":            "Распознавание (off, test, whispercpp, gigaam)",
	"speech_timeout":             "Время на чтение и распознавание записи",
	"whisper_binary":             "Путь к whisper-cli",
	"whisper_model":              "Путь к модели Whisper",
	"whisper_language":           "Язык записи для Whisper",
	"gigaam_binary":              "Путь к скрипту transcribe",
	"gigaam_model":               "Модель GigaAM",
	"gigaam_device":              "Устройство GigaAM (auto, cpu, mps)",
	"gigaam_cache_dir":           "Каталог кэша GigaAM",
	"llm_provider":               "Подготовка выжимки (off, test, gigachat)",
	"llm_timeout":                "Общее время на чтение расшифровки и выжимку",
	"gigachat_model":             "Модель GigaChat",
	"gigachat_scope":             "Область доступа ключа GigaChat",
	"gigachat_temperature":       "Температура GigaChat от 0 до 2",
	"gigachat_part_bytes":        "Размер фрагмента расшифровки в байтах",
	"gigachat_root_ca_pem":       "Корневые сертификаты GigaChat в PEM",
	"ui_status_poll_interval":    "Интервал обновления статуса открытой встречи",
	"ui_list_poll_interval":      "Интервал обновления списка встреч",
}

type settings map[string]string

func (s settings) lookup(name string) (string, bool) {
	v, ok := s[name]
	return v, ok
}

func parseFlags(args []string, help io.Writer) (settings, error) {
	flags := flag.NewFlagSet("httpapi", flag.ContinueOnError)
	// Стандартный разбор флагов может напечатать значение вместе с ошибкой.
	flags.SetOutput(io.Discard)
	flags.String("config", "", "Файл настроек сервера в JSON (HTTP_CONFIG)")
	for key, usage := range serverOptions {
		name := strings.ReplaceAll(key, "_", "-")
		if key == "s3_use_path_style" {
			flags.Bool(name, false, usage)
		} else {
			flags.String(name, "", usage)
		}
	}
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(help)
			fmt.Fprintln(help, "Запуск httpapi [флаги]. Время указывайте с единицами, например 5s, 4m или 1h.")
			flags.PrintDefaults()
			return nil, flag.ErrHelp
		}
		return nil, errors.New("проверьте аргументы запуска httpapi, список флагов доступен по --help")
	}

	overrides := make(settings)
	flags.Visit(func(f *flag.Flag) {
		name := strings.ToUpper(strings.ReplaceAll(f.Name, "-", "_"))
		if f.Name == "config" {
			name = "HTTP_CONFIG"
		}
		overrides[name] = f.Value.String()
	})
	return overrides, nil
}

func readSettings(args []string, envPath string, help io.Writer) (func(string) string, error) {
	overrides, err := parseFlags(args, help)
	if err != nil {
		return nil, err
	}
	file, err := godotenv.Read(envPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("не удалось прочитать или разобрать .env")
	}
	sources := []func(string) (string, bool){overrides.lookup, os.LookupEnv, settings(file).lookup}
	var defaults map[string]string
	get := func(name string) string {
		for _, lookup := range sources {
			if value, ok := lookup(name); ok {
				return value
			}
		}
		return defaults[name]
	}
	if path := get("HTTP_CONFIG"); path != "" {
		defaults, err = readJSONSettings(path)
		if err != nil {
			return nil, err
		}
	}
	if !publicDatabaseURL(overrides["DATABASE_URL"]) || !publicDatabaseURL(defaults["DATABASE_URL"]) {
		return nil, errors.New("укажите URL PostgreSQL без пароля, пароль задайте в PGPASSWORD")
	}
	// Лимит в байтах и в МиБ — одна настройка. Берём её из первого
	// источника, где она задана. Внутри источника предпочитаем МиБ.
	for _, lookup := range sources {
		if _, ok := lookup("RECORDING_MAX_MB"); ok {
			overrides["RECORDING_MAX_BYTES"] = ""
			break
		}
		if _, ok := lookup("RECORDING_MAX_BYTES"); ok {
			overrides["RECORDING_MAX_MB"] = ""
			break
		}
	}
	return get, nil
}

func readJSONSettings(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("не удалось прочитать файл настроек сервера, проверьте --config")
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return nil, errors.New("в файле настроек сервера ожидается объект JSON")
	}
	values := make(map[string]string, len(fields))
	for key, raw := range fields {
		if _, ok := serverOptions[key]; !ok {
			return nil, errors.New("в настройках сервера есть неизвестное поле JSON, проверьте json.example")
		}
		name := strings.ToUpper(key)
		var value string
		switch key {
		case "s3_use_path_style":
			var b bool
			err = json.Unmarshal(raw, &b)
			value = strconv.FormatBool(b)
		case "database_max_open_conns", "worker_concurrency", "recording_max_mb", "meeting_description_length",
			"gigachat_part_bytes", "gigachat_temperature":
			var n json.Number
			err = json.Unmarshal(raw, &n)
			value = n.String()
		default:
			err = json.Unmarshal(raw, &value)
		}
		if err != nil || string(raw) == "null" {
			return nil, fmt.Errorf("некорректный тип значения %s в JSON", name)
		}
		values[name] = value
	}
	return values, nil
}

func publicDatabaseURL(value string) bool {
	if value == "" {
		return true
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Opaque != "" {
		return false
	}
	if _, ok := u.User.Password(); ok {
		return false
	}
	for key := range u.Query() {
		if strings.Contains(strings.ToLower(key), "password") || strings.EqualFold(key, "passfile") {
			return false
		}
	}
	return true
}
