// Пакет meetings содержит общую логику работы со встречами и их владельцами.
package meetings

// Service управляет профилями пользователей.
type Service struct {
	users UserStore
}

// NewService создаёт сервис с хранилищем пользователей.
func NewService(users UserStore) *Service {
	return &Service{users: users}
}
