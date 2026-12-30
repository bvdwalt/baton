package queue

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func joinCheckout(t *testing.T, q *Queue, lane Lane, checkout string, limit, minute int) *Place {
	t.Helper()
	p, err := q.Join(Ticket{State: Waiting, Lane: lane, Command: checkout, Checkout: checkout, Limit: limit,
		Joined: noon.Add(time.Duration(minute) * time.Minute)})
	must(t, err)
	return p
}

func TestLimitCountsRunsInTheSameLane(t *testing.T) {
	q := open(t)
	a := joinCheckout(t, q, Dotnet, "a", 2, 0)
	b := joinCheckout(t, q, Dotnet, "b", 2, 1)
	c := joinCheckout(t, q, Dotnet, "c", 2, 2)
	web := joinCheckout(t, q, NPM, "web", 1, 3)
	expectBlockers(t, c, "a", "b")
	expectBlockers(t, a)
	expectBlockers(t, b)
	expectBlockers(t, c, "a", "b")
	expectBlockers(t, web)
	leave(t, a)
	expectBlockers(t, c)
}

func TestSameCheckoutTakesTurnsWithoutUsingASlot(t *testing.T) {
	q := open(t)
	first := joinCheckout(t, q, Dotnet, "a", 2, 0)
	expectBlockers(t, first)
	second := joinCheckout(t, q, Dotnet, "a", 2, 1)
	other := joinCheckout(t, q, Dotnet, "b", 2, 2)
	expectBlockers(t, second, "a")
	expectBlockers(t, other)
	leave(t, first)
	expectBlockers(t, second)
}

func TestTheLowestLimitCounts(t *testing.T) {
	for name, limits := range map[string][2]int{
		"running run has the lower limit": {1, 2},
		"waiting run has the lower limit": {2, 1},
	} {
		t.Run(name, func(t *testing.T) {
			q := open(t)
			a := joinCheckout(t, q, Dotnet, "a", limits[0], 0)
			b := joinCheckout(t, q, Dotnet, "b", limits[1], 1)
			expectBlockers(t, a)
			expectBlockers(t, b, "a")
		})
	}
}

func TestATicketWithoutALimitGetsTheDefault(t *testing.T) {
	file, err := os.Create(filepath.Join(t.TempDir(), "ticket"))
	must(t, err)
	defer func() { must(t, file.Close()) }()
	_, err = file.WriteString(`{"lane":"dotnet"}`)
	must(t, err)
	ticket, err := read(file)
	must(t, err)
	if ticket.Limit != DefaultLimit {
		t.Errorf("got limit %d, want %d", ticket.Limit, DefaultLimit)
	}
}

func TestARunWithALowLimitIsNotStarved(t *testing.T) {
	q := open(t)
	expectBlockers(t, joinCheckout(t, q, Dotnet, "a", 2, 0))
	joinCheckout(t, q, Dotnet, "single", 1, 1)
	expectBlockers(t, joinCheckout(t, q, Dotnet, "c", 2, 2), "a", "single")
}

func TestAloneWaitsForEveryRunWithinTheLimit(t *testing.T) {
	q := open(t)
	a := joinCheckout(t, q, Dotnet, "a", 3, 0)
	b := joinCheckout(t, q, Dotnet, "b", 3, 1)
	expectBlockers(t, a)
	expectBlockers(t, b)
	recipe := joinCheckout(t, q, Alone, "recipe", 1, 2)
	expectBlockers(t, recipe, "a", "b")
	expectBlockers(t, joinCheckout(t, q, Dotnet, "c", 3, 3), "recipe")
}
