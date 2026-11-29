package api

import (
	"context"
	"sync"
)

type BatchRunStatus struct {
	Pending int `json:"pending"`
	Running int `json:"running"`
}

type BatchRunQueue struct {
	mu      sync.Mutex
	cond    *sync.Cond
	queue   []int64
	running int
	closed  bool
	runFn   func(ctx context.Context, taskID int64)
}

func NewBatchRunQueue(concurrency int, runFn func(ctx context.Context, taskID int64)) *BatchRunQueue {
	if concurrency <= 0 {
		concurrency = 1
	}
	q := &BatchRunQueue{
		runFn: runFn,
	}
	q.cond = sync.NewCond(&q.mu)
	for i := 0; i < concurrency; i++ {
		go q.worker()
	}
	return q
}

func (q *BatchRunQueue) worker() {
	for {
		q.mu.Lock()
		for len(q.queue) == 0 && !q.closed {
			q.cond.Wait()
		}
		if q.closed && len(q.queue) == 0 {
			q.mu.Unlock()
			return
		}
		taskID := q.queue[0]
		q.queue = q.queue[1:]
		q.running++
		q.mu.Unlock()

		q.runFn(context.Background(), taskID)

		q.mu.Lock()
		q.running--
		q.mu.Unlock()
	}
}

func (q *BatchRunQueue) Enqueue(ids []int64) (int, BatchRunStatus) {
	q.mu.Lock()
	defer q.mu.Unlock()

	existing := make(map[int64]struct{}, len(q.queue))
	for _, id := range q.queue {
		existing[id] = struct{}{}
	}

	queued := 0
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, dup := existing[id]; dup {
			continue
		}
		existing[id] = struct{}{}
		q.queue = append(q.queue, id)
		queued++
	}
	if queued > 0 {
		q.cond.Broadcast()
	}
	return queued, BatchRunStatus{
		Pending: len(q.queue),
		Running: q.running,
	}
}

func (q *BatchRunQueue) Status() BatchRunStatus {
	q.mu.Lock()
	defer q.mu.Unlock()
	return BatchRunStatus{
		Pending: len(q.queue),
		Running: q.running,
	}
}

func (q *BatchRunQueue) Close() {
	q.mu.Lock()
	q.closed = true
	q.cond.Broadcast()
	q.mu.Unlock()
}
