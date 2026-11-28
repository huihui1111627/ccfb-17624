package sim

// eventQueue 是对象池化的二进制小顶堆，按事件时刻排序。
// 事件节点通过 pool 复用，长时间仿真不产生 GC 压力；无环形回绕问题。
type eventQueue struct {
	h    []*event
	pool []*event
	size int
}

func newEventQueue(horizon int64) *eventQueue {
	return &eventQueue{h: make([]*event, 0, 4096), pool: make([]*event, 0, 4096)}
}

func (q *eventQueue) Len() int { return q.size }

func (q *eventQueue) alloc(ev *event) *event {
	if n := len(q.pool); n > 0 {
		b := q.pool[n-1]
		q.pool = q.pool[:n-1]
		*b = *ev
		return b
	}
	cp := *ev
	return &cp
}

func (q *eventQueue) free(e *event) { q.pool = append(q.pool, e) }

func (q *eventQueue) push(ev *event) {
	e := q.alloc(ev)
	q.h = append(q.h, e)
	q.size++
	q.up(q.size - 1)
}

func (q *eventQueue) up(i int) {
	for i > 0 {
		parent := (i - 1) / 2
		if q.h[parent].when <= q.h[i].when {
			break
		}
		q.h[parent], q.h[i] = q.h[i], q.h[parent]
		i = parent
	}
}

func (q *eventQueue) down(i, n int) {
	for {
		left := 2*i + 1
		right := left + 1
		smallest := i
		if left < n && q.h[left].when < q.h[smallest].when {
			smallest = left
		}
		if right < n && q.h[right].when < q.h[smallest].when {
			smallest = right
		}
		if smallest == i {
			break
		}
		q.h[i], q.h[smallest] = q.h[smallest], q.h[i]
		i = smallest
	}
}

// pop 返回时刻最小的事件；队列为空时返回 nil。
func (q *eventQueue) pop() *event {
	if q.size == 0 {
		return nil
	}
	top := q.h[0]
	q.size--
	if q.size > 0 {
		q.h[0] = q.h[q.size]
		q.down(0, q.size)
	}
	q.h[q.size] = nil
	q.h = q.h[:q.size]
	ev := *top
	q.free(top)
	return &ev
}
