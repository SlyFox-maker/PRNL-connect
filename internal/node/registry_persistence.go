package node

import (
	"time"
)

const registrySaveDebounce = 500 * time.Millisecond

func (n *Node) requestRegistrySave() {
	if n == nil || n.registryPath == "" || n.registryLoadErr != nil {
		return
	}
	select {
	case n.registrySave <- struct{}{}:
	default:
	}
}

// runRegistryPersistence coalesces address and peer updates into one bounded
// writer. Close performs a final synchronous save after this worker stops.
func (n *Node) runRegistryPersistence() {
	defer n.workers.Done()
	for {
		select {
		case <-n.ctx.Done():
			return
		case <-n.registrySave:
		}

		timer := time.NewTimer(registrySaveDebounce)
	coalesce:
		for {
			select {
			case <-n.ctx.Done():
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				return
			case <-n.registrySave:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(registrySaveDebounce)
			case <-timer.C:
				break coalesce
			}
		}

		if err := n.registry.save(n.registryPath, time.Now()); err != nil {
			n.emit(Event{Kind: "registry-save-failed", Err: err})
		}
	}
}
