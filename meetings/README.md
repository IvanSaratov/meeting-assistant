# Библиотека meetings

Приложение подтверждает личность пользователя и передаёт источник и внешний ID. По этой паре `GetOrCreateUser` находит профиль или создаёт его при первом обращении.

Для PostgreSQL сначала примените миграции. Откройте пул через `postgres.Open(ctx, dsn)` при запуске приложения и закройте его через `db.Close()` при выходе. [Команды для миграций](../README.md#миграции-postgresql)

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
	return service.GetOrCreateUser(ctx, meetings.Identity{Source: "telegram", ExternalID: verifiedID})
}
```

Регистр, пробелы и ведущие нули учитываются. Например, `"0042"` и `"42"` — разные ID. Если поле пустое или состоит из пробелов, `errors.Is(err, meetings.ErrInvalidIdentity)` вернёт `true`.

Для своего хранилища реализуйте `meetings.UserStore`. Даже при одновременных запросах с одной парой оно должно вернуть один и тот же профиль.
