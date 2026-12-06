// Пакет disk хранит оригиналы записей в выделенном каталоге.
//
// Deprecated: используйте github.com/IvanSaratov/meeting-assistant/meetings/storage/disk.
package disk

import storagedisk "github.com/IvanSaratov/meeting-assistant/meetings/storage/disk"

type OriginalStore = storagedisk.OriginalStore

func NewOriginalStore(dir string) (*OriginalStore, error) {
	return storagedisk.NewOriginalStore(dir)
}
