package application

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cachepurge/domain"
)

type fakeReceipts struct {
	op      domain.Operation
	applied bool
}

func (r *fakeReceipts) PurgeReceipt() (domain.Operation, bool, error) {
	return r.op, r.applied, nil
}

func (r *fakeReceipts) ClearPurgeReceipt() error {
	*r = fakeReceipts{}
	return nil
}

type fakePanel struct {
	op           domain.Operation
	states       []string
	failResponse bool
}

func (p *fakePanel) Outstanding(context.Context) ([]domain.Operation, error) {
	if p.op.ID != "" {
		return []domain.Operation{p.op}, nil
	}
	return nil, nil
}

func (p *fakePanel) Acknowledge(_ context.Context, _ string, state string) error {
	p.states = append(p.states, state)
	if state == "applied" {
		p.op = domain.Operation{}
		if p.failResponse {
			p.failResponse = false
			return errors.New("acknowledgement response lost")
		}
	}
	return nil
}

func TestReconciliationResumesReceiptAndRetriesAcknowledgement(t *testing.T) {
	op := domain.Operation{ID: "operation", Hostname: "cdn.example"}
	panel := &fakePanel{op: op, failResponse: true}
	receipts := &fakeReceipts{}
	runs := 0
	worker := New(panel, receipts, func(_ context.Context, operation domain.Operation) error {
		runs++
		receipts.op = operation
		if runs == 1 {
			return errors.New("storage unavailable")
		}
		receipts.applied = true
		return nil
	})

	for attempt := 1; attempt <= 3; attempt++ {
		err := worker.reconcile(t.Context())
		if (err != nil) != (attempt < 3) {
			t.Fatalf("reconcile attempt %d: %v", attempt, err)
		}
	}
	if runs != 2 || receipts.op.ID != "" || !reflect.DeepEqual(panel.states, []string{"failed", "applied", "applied"}) {
		t.Fatalf("apply attempts %d, receipt %+v, states %v", runs, receipts.op, panel.states)
	}
}
