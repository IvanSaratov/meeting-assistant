# Библиотека встреч

Пакет `meetings` позволяет приложению найти профиль пользователя или создать его при первом обращении. Приложение подтверждает личность и передаёт пару `Source` и `ExternalID`. Источник обозначает систему, которая выдала идентификатор. Например, если CLI и бот подтверждают пользователя через Telegram, оба передают `Source: "telegram"`.

## Подключение к приложению

Сначала примените миграцию и откройте пул через `postgres.Open(ctx, dsn)`. Передайте пул сервису один раз при запуске приложения и закройте его при завершении. [Инструкция по подключению и миграциям](../README.md#подключение-к-postgresql)

```go
package client

import (
	"context"
	"database/sql"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/postgres"
)

func newService(db *sql.DB) *meetings.Service {
	return meetings.NewService(postgres.NewUserStore(db))
}

func telegramProfile(ctx context.Context, service *meetings.Service, verifiedID string) (meetings.User, error) {
	return service.GetOrCreateUser(ctx, meetings.Identity{
		Source:     "telegram",
		ExternalID: verifiedID,
	})
}
```

При повторном обращении с той же парой приложение получает прежние `User.ID` и `User.CreatedAt`. Регистр, пробелы и ведущие нули значимы. Например, `"0042"` и `"42"` обозначают разные внешние идентификаторы. Пустое или целиком пробельное поле даёт ошибку, которую можно проверить через `errors.Is(err, meetings.ErrInvalidIdentity)`. Контекст вызова передаётся хранилищу, а ошибки хранилища сохраняют исходную причину для `errors.Is`.

## Своё хранилище

Передайте свою реализацию `meetings.UserStore` в `meetings.NewService`. Интерфейс содержит один метод — `GetOrCreateUser(context.Context, meetings.Identity) (meetings.User, error)`. Хранилище отвечает за уникальность профиля по паре идентификаторов, в том числе при одновременных обращениях.
