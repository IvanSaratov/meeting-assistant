package meetings

// Service управляет встречами и профилями пользователей.
type Service struct {
	users      UserStore
	recordings *RecordingConfig
}

// NewService создаёт сервис с хранилищем пользователей.
func NewService(users UserStore) *Service {
	return &Service{users: users}
}
