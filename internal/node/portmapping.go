package node

import (
	"errors"
)

func (n *Node) runPortMappingEvents() {
	defer n.workers.Done()
	for {
		select {
		case <-n.ctx.Done():
			return
		case incoming, ok := <-n.portMapping.Events():
			if !ok {
				return
			}
			event := incoming
			nodeEvent := Event{Kind: "port-mapping-" + incoming.Kind, PortMapping: &event}
			if incoming.Reason != "" {
				nodeEvent.Err = errors.New(incoming.Reason)
			}
			n.emit(nodeEvent)
		}
	}
}
