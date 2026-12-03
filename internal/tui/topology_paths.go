package tui

import (
	"container/heap"
	"math"

	"github.com/libp2p/go-libp2p/core/peer"
)

type topologyRouteQueueItem struct {
	point topologyPoint
	cost  int
	est   int
	index int
}

type topologyRouteQueue []*topologyRouteQueueItem

func (q topologyRouteQueue) Len() int { return len(q) }
func (q topologyRouteQueue) Less(i, j int) bool {
	if q[i].est != q[j].est {
		return q[i].est < q[j].est
	}
	if q[i].cost != q[j].cost {
		return q[i].cost < q[j].cost
	}
	if q[i].point.y != q[j].point.y {
		return q[i].point.y < q[j].point.y
	}
	return q[i].point.x < q[j].point.x
}
func (q topologyRouteQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *topologyRouteQueue) Push(value any) {
	item := value.(*topologyRouteQueueItem)
	item.index = len(*q)
	*q = append(*q, item)
}
func (q *topologyRouteQueue) Pop() any {
	old := *q
	last := old[len(old)-1]
	old[len(old)-1] = nil
	*q = old[:len(old)-1]
	return last
}

func topologyRoutedEdgePoints(width, height int, edge topologyEdge, nodes []topologyNode, positions map[peer.ID]topologyPoint, labels map[peer.ID]topologyLabelBox, ascii bool, nodeRadius, selectedRadius float64) []topologyPoint {
	from, fromOK := positions[edge.from]
	to, toOK := positions[edge.to]
	if !fromOK || !toOK || width <= 0 || height <= 0 {
		return nil
	}
	blocked := make([][]bool, height)
	for y := range blocked {
		blocked[y] = make([]bool, width)
	}
	for _, box := range labels {
		blockTopologyRect(blocked, width, height, [4]int{box.x, box.y, box.x + box.width, box.y + len(box.lines)})
	}
	for _, item := range nodes {
		if item.id == edge.from || item.id == edge.to {
			continue
		}
		center, ok := positions[item.id]
		if !ok {
			continue
		}
		blockTopologyRect(blocked, width, height, topologyNodeRectWithRadii(center, item, ascii, nodeRadius, selectedRadius))
	}
	cells := topologyCellPath(width, height, from, to, blocked)
	if len(cells) < 2 {
		return nil
	}
	cells = simplifyTopologyCellPath(cells, blocked)
	if ascii {
		return topologyExpandCellPath(cells)
	}
	fromRadius, toRadius := nodeRadius, nodeRadius
	for _, item := range nodes {
		if item.id == edge.from && item.selected {
			fromRadius = selectedRadius
		}
		if item.id == edge.to && item.selected {
			toRadius = selectedRadius
		}
	}
	pixels := topologyCellsToPixels(cells)
	pixels = topologyClipPathToCircle(pixels, from, fromRadius, true)
	pixels = topologyClipPathToCircle(pixels, to, toRadius, false)
	return pixels
}

func topologyExpandCellPath(path []topologyPoint) []topologyPoint {
	if len(path) < 2 {
		return path
	}
	expanded := []topologyPoint{path[0]}
	for index := 1; index < len(path); index++ {
		segment := topologyLine(path[index-1], path[index])
		expanded = append(expanded, segment[1:]...)
	}
	return expanded
}

func blockTopologyRect(blocked [][]bool, width, height int, rect [4]int) {
	for y := max(0, rect[1]); y < min(height, rect[3]); y++ {
		for x := max(0, rect[0]); x < min(width, rect[2]); x++ {
			blocked[y][x] = true
		}
	}
}

func topologyCellPath(width, height int, start, goal topologyPoint, blocked [][]bool) []topologyPoint {
	if start.x < 0 || start.y < 0 || start.x >= width || start.y >= height || goal.x < 0 || goal.y < 0 || goal.x >= width || goal.y >= height {
		return nil
	}
	if start == goal {
		return []topologyPoint{start}
	}
	index := func(point topologyPoint) int { return point.y*width + point.x }
	startIndex, goalIndex := index(start), index(goal)
	costs := make([]int, width*height)
	parents := make([]int, width*height)
	for i := range costs {
		costs[i], parents[i] = math.MaxInt, -1
	}
	costs[startIndex] = 0
	queue := topologyRouteQueue{}
	heap.Push(&queue, &topologyRouteQueueItem{point: start, est: topologyOctileDistance(start, goal)})
	directions := [...]topologyPoint{{x: 1}, {x: -1}, {y: 1}, {y: -1}, {x: 1, y: 1}, {x: 1, y: -1}, {x: -1, y: 1}, {x: -1, y: -1}}
	for queue.Len() > 0 {
		current := heap.Pop(&queue).(*topologyRouteQueueItem)
		currentIndex := index(current.point)
		if current.cost != costs[currentIndex] {
			continue
		}
		if currentIndex == goalIndex {
			return topologyReconstructCellPath(parents, width, startIndex, goalIndex)
		}
		for _, direction := range directions {
			next := topologyPoint{x: current.point.x + direction.x, y: current.point.y + direction.y}
			if next.x < 0 || next.y < 0 || next.x >= width || next.y >= height || blocked[next.y][next.x] {
				continue
			}
			diagonal := direction.x != 0 && direction.y != 0
			if diagonal && (blocked[current.point.y][next.x] || blocked[next.y][current.point.x]) {
				continue
			}
			moveCost := 10
			if diagonal {
				moveCost = 14
			}
			nextIndex := index(next)
			candidateCost := current.cost + moveCost
			if candidateCost >= costs[nextIndex] {
				continue
			}
			costs[nextIndex] = candidateCost
			parents[nextIndex] = currentIndex
			heap.Push(&queue, &topologyRouteQueueItem{point: next, cost: candidateCost, est: candidateCost + topologyOctileDistance(next, goal)})
		}
	}
	return nil
}

func topologyOctileDistance(left, right topologyPoint) int {
	dx, dy := absInt(left.x-right.x), absInt(left.y-right.y)
	short, long := min(dx, dy), max(dx, dy)
	return long*10 + short*4
}

func topologyReconstructCellPath(parents []int, width, start, goal int) []topologyPoint {
	indices := make([]int, 0, 32)
	for current := goal; current >= 0; current = parents[current] {
		indices = append(indices, current)
		if current == start {
			break
		}
	}
	if len(indices) == 0 || indices[len(indices)-1] != start {
		return nil
	}
	path := make([]topologyPoint, len(indices))
	for i, value := range indices {
		path[len(indices)-1-i] = topologyPoint{x: value % width, y: value / width}
	}
	return path
}

func simplifyTopologyCellPath(path []topologyPoint, blocked [][]bool) []topologyPoint {
	if len(path) < 3 {
		return path
	}
	result := []topologyPoint{path[0]}
	for start := 0; start < len(path)-1; {
		end := len(path) - 1
		for end > start+1 && !topologyCellSegmentClear(path[start], path[end], blocked) {
			end--
		}
		result = append(result, path[end])
		start = end
	}
	return result
}

func topologyCellSegmentClear(from, to topologyPoint, blocked [][]bool) bool {
	for _, point := range topologyLine(from, to) {
		if point.y >= 0 && point.y < len(blocked) && point.x >= 0 && point.x < len(blocked[point.y]) && blocked[point.y][point.x] {
			return false
		}
	}
	return true
}

func topologyCellsToPixels(cells []topologyPoint) []topologyPoint {
	if len(cells) == 0 {
		return nil
	}
	toPixel := func(point topologyPoint) topologyPoint { return topologyPoint{x: point.x*2 + 1, y: point.y*4 + 2} }
	pixels := []topologyPoint{toPixel(cells[0])}
	for i := 1; i < len(cells); i++ {
		segment := topologyLine(toPixel(cells[i-1]), toPixel(cells[i]))
		pixels = append(pixels, segment[1:]...)
	}
	return pixels
}

func topologyClipPathToCircle(path []topologyPoint, center topologyPoint, radius float64, fromStart bool) []topologyPoint {
	if len(path) < 2 || radius <= 0 {
		return path
	}
	centerPixel := topologyPoint{x: center.x*2 + 1, y: center.y*4 + 2}
	if !fromStart {
		reversed := make([]topologyPoint, len(path))
		for i := range path {
			reversed[len(path)-1-i] = path[i]
		}
		clipped := topologyClipPathToCircle(reversed, center, radius, true)
		if len(clipped) == 0 {
			return nil
		}
		result := make([]topologyPoint, len(clipped))
		for i := range clipped {
			result[len(clipped)-1-i] = clipped[i]
		}
		return result
	}
	for i, point := range path {
		dx, dy := float64(point.x-centerPixel.x), float64(point.y-centerPixel.y)
		distance := math.Hypot(dx, dy)
		if distance < radius || distance == 0 {
			continue
		}
		boundary := topologyPoint{x: int(math.Round(float64(centerPixel.x) + dx*radius/distance)), y: int(math.Round(float64(centerPixel.y) + dy*radius/distance))}
		clipped := make([]topologyPoint, 0, len(path)-i+1)
		clipped = append(clipped, boundary)
		if boundary != point {
			clipped = append(clipped, point)
		}
		clipped = append(clipped, path[i+1:]...)
		return clipped
	}
	return nil
}
