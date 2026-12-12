package application

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/domain"
)

var (
	ErrMissing  = errors.New("DNS zone state not initialized")
	ErrConflict = errors.New("DNS zone revision changed or a publication is pending")
	ErrUnready  = errors.New("proxied CDN route has no ready public edge")
	ErrPublish  = errors.New("DNS publication is pending reconciliation")
	ErrRejected = errors.New("PowerDNS rejected the candidate record sets")
)

type Revision struct {
	Number  int64
	Records []domain.RecordSet
}

type Publication struct {
	Revision   Revision
	BaseSerial *uint32
}

type State struct {
	Generation       int64
	Desired          Revision
	Published        Revision
	Previous         *Revision
	Pending          *Publication
	Serial           uint32
	LastError        string
	Challenges       []domain.Challenge
	ChallengeDirty   bool
	RetireAfter      map[string]time.Time
	PublishedTargets map[string][]string
}

type Store interface {
	Load(context.Context, string) (State, error)
	Save(context.Context, string, State) error
}

type ServedZone struct {
	Serial  uint32
	Answers []domain.Answer
}

type Publisher interface {
	Read(context.Context) (ServedZone, error)
	Replace(context.Context, ServedZone, []domain.Answer) error
	AuthoritativeSerial(context.Context) (uint32, error)
}

type EdgeTargets interface {
	ReadyAddresses(context.Context, []string) (map[string][]string, error)
}

type Service struct {
	zone      domain.Zone
	store     Store
	publisher Publisher
	edge      EdgeTargets
	gate      chan struct{}
	now       func() time.Time
}

func New(zone domain.Zone, store Store, publisher Publisher, edge EdgeTargets) *Service {
	return &Service{zone: zone, store: store, publisher: publisher, edge: edge, gate: make(chan struct{}, 1), now: time.Now}
}

// SetEdgeTargets wires the fleet before the service starts handling requests.
func (s *Service) SetEdgeTargets(verifier EdgeTargets) { s.edge = verifier }

func (s *Service) OwnsHost(host string) bool { return s.zone.OwnsHost(host) }

type View struct {
	Zone    string
	State   State
	Answers []domain.Answer
}

func (s *Service) Get(ctx context.Context) (View, error) {
	state, err := s.load(ctx)
	if err != nil {
		return View{}, err
	}
	answers, err := s.zone.Render(state.Desired.Records, nil, state.PublishedTargets)
	return View{Zone: s.zone.Name, State: state, Answers: answers}, err
}

func (s *Service) Edit(ctx context.Context, expected int64, records []domain.RecordSet) error {
	records, err := s.zone.Normalize(records)
	if err != nil {
		return err
	}
	return s.change(ctx, func(state *State) error {
		if state.Desired.Number != expected {
			return ErrConflict
		}
		state.Desired = Revision{Number: expected + 1, Records: records}
		return s.save(ctx, state)
	})
}

func (s *Service) Publish(ctx context.Context, expected int64) error {
	return s.change(ctx, func(state *State) error {
		if state.Desired.Number != expected {
			return ErrConflict
		}
		if state.Pending != nil {
			if state.Pending.Revision.Number != expected {
				return ErrConflict
			}
			return s.publishPending(ctx, state)
		}
		if state.Published.Number == expected {
			return nil
		}
		return s.beginPublication(ctx, state, state.Desired)
	})
}

func (s *Service) Rollback(ctx context.Context, expected int64) error {
	return s.change(ctx, func(state *State) error {
		if state.Desired.Number != expected || state.Pending != nil || state.Previous == nil {
			return ErrConflict
		}
		return s.beginPublication(ctx, state, Revision{Number: expected + 1, Records: state.Previous.Records})
	})
}

func (s *Service) beginPublication(ctx context.Context, state *State, revision Revision) error {
	targets, err := s.targets(ctx, revision)
	if err != nil {
		return err
	}
	if err := requireNewTargets(state.Published, revision, targets); err != nil {
		return errors.Join(err, s.saveFailure(ctx, state, "A new proxied hostname needs a publicly reachable edge with its route and certificate"))
	}
	if _, err := s.zone.Render(revision.Records, state.Challenges, targets); err != nil {
		return err
	}
	state.Desired = revision
	state.Pending = &Publication{Revision: revision}
	state.LastError = ""
	if err := s.save(ctx, state); err != nil {
		return err
	}
	return s.applyPublication(ctx, state, targets)
}

func (s *Service) publishPending(ctx context.Context, state *State) error {
	targets, err := s.targets(ctx, state.Pending.Revision)
	if err != nil {
		return s.publicationFailure(ctx, state, err)
	}
	if err := requireNewTargets(state.Published, state.Pending.Revision, targets); err != nil {
		return s.publicationFailure(ctx, state, err)
	}
	return s.applyPublication(ctx, state, targets)
}

func (s *Service) applyPublication(ctx context.Context, state *State, targets map[string][]string) error {
	pending := state.Pending
	answers, err := s.zone.Render(pending.Revision.Records, state.Challenges, targets)
	if err != nil {
		return err
	}
	actual, err := s.publisher.Read(ctx)
	if err != nil {
		return s.publicationFailure(ctx, state, err)
	}
	if pending.BaseSerial == nil {
		base := actual.Serial
		pending.BaseSerial = &base
		if err := s.save(ctx, state); err != nil {
			return err
		}
	}
	if !published(actual, *pending.BaseSerial, answers) {
		before := actual.Serial
		writeErr := s.publisher.Replace(ctx, actual, answers)
		actual, err = s.publisher.Read(ctx)
		if errors.Is(writeErr, ErrRejected) && err == nil && actual.Serial == before {
			state.Pending = nil
			return errors.Join(fmt.Errorf("%w: %w", domain.ErrInvalid, ErrRejected), s.saveFailure(ctx, state, ErrRejected.Error()))
		}
		if err != nil || !published(actual, *pending.BaseSerial, answers) {
			return s.publicationFailure(ctx, state, errors.Join(writeErr, err, errors.New("published record sets or serial not confirmed")))
		}
	}
	if err := s.confirmSerial(ctx, actual.Serial); err != nil {
		return s.publicationFailure(ctx, state, err)
	}
	previous := state.Published
	s.recordRetirementDeadlines(state, previous, pending.Revision)
	state.Published = pending.Revision
	state.PublishedTargets = targets
	state.Previous = &previous
	state.Pending = nil
	state.Serial = actual.Serial
	state.LastError = ""
	state.ChallengeDirty = false
	return s.save(ctx, state)
}

func (s *Service) WithCDNProtection(ctx context.Context, change func(blocked func(string) bool) error) error {
	return s.change(ctx, func(state *State) error {
		return change(func(host string) bool {
			host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
			return usesRoute(state.Published, host) ||
				state.Pending != nil && usesRoute(state.Pending.Revision, host) ||
				s.now().Before(state.RetireAfter[host])
		})
	})
}

func (s *Service) recordRetirementDeadlines(state *State, previous, next Revision) {
	now := s.now().UTC()
	for host, deadline := range state.RetireAfter {
		if !now.Before(deadline) {
			delete(state.RetireAfter, host)
		}
	}
	for _, record := range previous.Records {
		if record.Route == "" || routeTTL(next, record.Route) >= record.TTL {
			continue
		}
		if state.RetireAfter == nil {
			state.RetireAfter = make(map[string]time.Time)
		}
		deadline := now.Add(time.Duration(record.TTL) * time.Second)
		if deadline.After(state.RetireAfter[record.Route]) {
			state.RetireAfter[record.Route] = deadline
		}
	}
}

func usesRoute(revision Revision, host string) bool {
	return routeTTL(revision, host) > 0
}

func routeTTL(revision Revision, host string) uint32 {
	if host != "" {
		for _, record := range revision.Records {
			if record.Route == host {
				return record.TTL
			}
		}
	}
	return 0
}

func published(actual ServedZone, base uint32, expected []domain.Answer) bool {
	// RFC 1982 serial comparison also handles the wrap from MaxUint32 to zero.
	advance := actual.Serial - base
	return advance > 0 && advance < 1<<31 && EqualAnswers(actual.Answers, expected)
}

func EqualAnswers(actual, expected []domain.Answer) bool {
	if len(actual) != len(expected) {
		return false
	}
	sets := make(map[[2]string]domain.Answer, len(actual))
	for _, record := range actual {
		sets[[2]string{record.Owner, record.Type}] = record
	}
	for _, record := range expected {
		other, exists := sets[[2]string{record.Owner, record.Type}]
		if !exists || record.TTL != other.TTL || !slices.Equal(sorted(record.Values), sorted(other.Values)) {
			return false
		}
	}
	return true
}

func sorted(values []string) []string {
	result := slices.Clone(values)
	slices.Sort(result)
	return result
}

func (s *Service) targets(ctx context.Context, revision Revision) (map[string][]string, error) {
	hosts := make([]string, 0)
	for _, record := range revision.Records {
		if record.Route != "" {
			hosts = append(hosts, record.Route)
		}
	}
	if len(hosts) == 0 {
		return nil, nil
	}
	if s.edge == nil {
		return map[string][]string{}, nil
	}
	return s.edge.ReadyAddresses(ctx, hosts)
}

func requireNewTargets(current, next Revision, targets map[string][]string) error {
	for _, record := range next.Records {
		if record.Route != "" && !usesRoute(current, record.Route) && len(targets[record.Route]) == 0 {
			return fmt.Errorf("%w: %s", ErrUnready, record.Route)
		}
	}
	return nil
}

func (s *Service) confirmSerial(ctx context.Context, expected uint32) error {
	actual, err := s.publisher.AuthoritativeSerial(ctx)
	if err != nil {
		return err
	}
	if actual != expected {
		return fmt.Errorf("PowerDNS serves SOA serial %d, expected %d", actual, expected)
	}
	return nil
}

func (s *Service) publicationFailure(ctx context.Context, state *State, cause error) error {
	err := fmt.Errorf("%w: %v", ErrPublish, cause)
	return errors.Join(err, s.saveFailure(ctx, state, "PowerDNS publication could not be confirmed"))
}

func (s *Service) saveFailure(ctx context.Context, state *State, message string) error {
	if message == state.LastError {
		return nil
	}
	state.LastError = message
	return s.save(ctx, state)
}

func (s *Service) SetChallenge(ctx context.Context, hostname, value string, present bool) error {
	challenge, err := s.zone.Challenge(hostname, value)
	if err != nil {
		return err
	}
	return s.change(ctx, func(state *State) error {
		if state.Pending != nil {
			if err := s.publishPending(ctx, state); err != nil {
				return err
			}
		}
		index := slices.Index(state.Challenges, challenge)
		switch {
		case present && index == -1:
			state.Challenges = append(state.Challenges, challenge)
		case !present && index != -1:
			state.Challenges = slices.Delete(state.Challenges, index, index+1)
		default:
			if !state.ChallengeDirty {
				return nil
			}
			return s.syncChallenges(ctx, state)
		}
		if _, err := s.zone.Render(state.Published.Records, state.Challenges, state.PublishedTargets); err != nil {
			return err
		}
		state.ChallengeDirty = true
		if err := s.save(ctx, state); err != nil {
			return err
		}
		return s.syncChallenges(ctx, state)
	})
}

func (s *Service) syncChallenges(ctx context.Context, state *State) error {
	answers, err := s.zone.Render(state.Published.Records, state.Challenges, state.PublishedTargets)
	if err != nil {
		return err
	}
	actual, err := s.publisher.Read(ctx)
	if err != nil {
		return err
	}
	if !EqualAnswers(actual.Answers, answers) {
		writeErr := s.publisher.Replace(ctx, actual, answers)
		actual, err = s.publisher.Read(ctx)
		if err != nil || !EqualAnswers(actual.Answers, answers) {
			return errors.Join(writeErr, err, errors.New("ACME TXT changes not confirmed"))
		}
	}
	if err := s.confirmSerial(ctx, actual.Serial); err != nil {
		return err
	}
	state.Serial = actual.Serial
	state.ChallengeDirty = false
	return s.save(ctx, state)
}

func (s *Service) Reconcile(ctx context.Context) error {
	return s.change(ctx, func(state *State) error {
		if state.Pending != nil {
			return s.publishPending(ctx, state)
		}
		targets, err := s.targets(ctx, state.Published)
		if err != nil {
			return err
		}
		if state.ChallengeDirty || state.Serial == 0 || (targets == nil) != (state.PublishedTargets == nil) || !maps.EqualFunc(targets, state.PublishedTargets, slices.Equal[[]string]) {
			state.PublishedTargets = targets
			return s.syncChallenges(ctx, state)
		}
		return nil
	})
}

func (s *Service) Run(ctx context.Context, interval time.Duration, onError func(error)) {
	backoff := interval
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := s.Reconcile(attempt)
		cancel()
		delay := interval
		if err != nil && ctx.Err() == nil {
			onError(err)
			delay = backoff + rand.N(backoff/4)
			backoff = min(backoff*2, time.Minute)
		} else {
			backoff = interval
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (s *Service) change(ctx context.Context, operation func(*State) error) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case s.gate <- struct{}{}:
		defer func() { <-s.gate }()
	}
	state, err := s.load(ctx)
	if err != nil {
		return err
	}
	if state.Generation == 0 && s.zone.Name != "cdn.test." {
		// A fresh control panel must not take over records maintained elsewhere.
		actual, err := s.publisher.Read(ctx)
		if err != nil {
			return err
		}
		initial, err := s.zone.Render(state.Published.Records, nil, state.PublishedTargets)
		if err != nil {
			return err
		}
		if !EqualAnswers(actual.Answers, initial) {
			return errors.New("managed PowerDNS zone must begin with only its zone infrastructure records")
		}
		if err := s.confirmSerial(ctx, actual.Serial); err != nil {
			return err
		}
		state.Serial = actual.Serial
		if err := s.save(ctx, &state); err != nil {
			return err
		}
	}
	return operation(&state)
}

func (s *Service) load(ctx context.Context) (State, error) {
	state, err := s.store.Load(ctx, s.zone.Name)
	if errors.Is(err, ErrMissing) {
		return State{Desired: Revision{Number: 1, Records: s.zone.Fixture()}, Published: Revision{Records: s.zone.Fixture()}}, nil
	}
	return state, err
}

func (s *Service) save(ctx context.Context, state *State) error {
	if err := s.store.Save(ctx, s.zone.Name, *state); err != nil {
		return err
	}
	state.Generation++
	return nil
}
