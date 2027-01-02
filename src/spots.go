package dingo

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"dingo/src/connect"
)

// Dingo knows some of the places in the history by name. The owner names some, an agent can
// name a single stay, as by a receipt, and for the rest the connector looks up which shops,
// restaurants and the like are where they stayed. All of it is kept next to the history,
// which stays as it is. What was said last counts, and nothing is deleted.

const spotsRule = `
- Places in that history can have names. A line with "probably" is a guess from the map, with others that it could be. In visits, name is the best guess, kind is like restaurant, cafe or fitness center, sure is 1 if {owner} or you named it or it is the only one on the map at that address, and others lists what else it could be. For "which restaurants" look at kind, and for one place at name and others, with LIKE.
  When {owner} says what a place is, save it: {dingo} places name "<name>" ["<time they were there>" or "<latitude>,<longitude>"] [<meters around it>]
  Without a time or coordinates it is where they are now: if it prints that the last report is more than 20 minutes old, run {dingo} where and name it again with those coordinates. It names all stays there, before and after, within 50 meters, so give more meters for somewhere large, and an empty name to take one back. {dingo} places names lists them.
  To say what a single stay was, such as one shop of several next to each other, run: {dingo} places was "<name>" "<time they were there>" [<kind>]
- Be smart about where they were: use whatever else you have access to in this chat to help confirm it, above all for a place with no name or a "probably". If it clearly shows what a stay was, save that with places was. If nothing does, say that it is a guess.
  Learn their regular places the same way, like home, work, a gym or a friend's. When you look at the history and they keep going somewhere that has no name, work out what it is from their email and whatever else you have access to, together with when and how long they go. If that is clear, save it with places name and mention it, so that they can correct you. If it isn't, ask them once.`

const (
	stayFor      = 10 * time.Minute // as short as a stay can be to look up what is there
	sameSpot     = 40               // meters within which one lookup or name is for the same place
	besideSpot   = 25               // meters within which a business with another address can be it
	nameAround   = 50               // meters that a name is for, if not said
	lookAgain    = 180 * 24 * time.Hour
	nameEvery    = 5 * time.Minute
	lookAfterBad = time.Hour
)

const spotsSchema = `
CREATE TABLE IF NOT EXISTS names (
	at INTEGER NOT NULL, -- when it was said, in milliseconds since 1970
	latitude REAL NOT NULL,
	longitude REAL NOT NULL,
	meters REAL NOT NULL, -- around it
	name TEXT NOT NULL, -- empty if it was taken back
	kind TEXT NOT NULL,
	first INTEGER NOT NULL, -- if it is for a single stay, when that was, else 0
	last INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS lookups (
	at INTEGER NOT NULL,
	latitude REAL NOT NULL,
	longitude REAL NOT NULL,
	found TEXT NOT NULL -- the businesses around it, in JSON
);
CREATE TRIGGER IF NOT EXISTS names_stay BEFORE DELETE ON names BEGIN SELECT RAISE(ABORT, 'names are kept for good'); END;
CREATE TRIGGER IF NOT EXISTS names_same BEFORE UPDATE ON names BEGIN SELECT RAISE(ABORT, 'names are kept as they were'); END;
CREATE TRIGGER IF NOT EXISTS lookups_stay BEFORE DELETE ON lookups BEGIN SELECT RAISE(ABORT, 'lookups are kept for good'); END;
CREATE TRIGGER IF NOT EXISTS lookups_same BEFORE UPDATE ON lookups BEGIN SELECT RAISE(ABORT, 'lookups are kept as they were'); END;`

// spotName is what somebody said that a place is.
type spotName struct {
	place       // the middle of it
	meters      float64
	name, kind  string
	first, last int64 // of the stay that it is for, or 0
}

// spotLookup is which businesses were around a place, at a time.
type spotLookup struct {
	place
	found []connect.Business
}

// spots is all that is known of places.
type spots struct {
	names   []spotName // the last said first
	lookups []spotLookup
}

// label is what a visit was to.
type label struct {
	name, kind string
	sure       bool
	others     []string // that it could be too
}

func (h *places) spots() (s spots, err error) {
	rows, err := h.db.Query(`SELECT at, latitude, longitude, meters, name, kind, first, last FROM names ORDER BY rowid DESC`)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	for rows.Next() {
		var n spotName
		if err := rows.Scan(&n.Seen, &n.Latitude, &n.Longitude, &n.meters, &n.name, &n.kind, &n.first, &n.last); err != nil {
			return s, err
		}
		s.names = append(s.names, n)
	}
	if err := rows.Err(); err != nil {
		return s, err
	}
	rows, err = h.db.Query(`SELECT at, latitude, longitude, found FROM lookups`)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	for rows.Next() {
		var l spotLookup
		var found string
		if err := rows.Scan(&l.Seen, &l.Latitude, &l.Longitude, &found); err != nil {
			return s, err
		}
		if err := json.Unmarshal([]byte(found), &l.found); err != nil {
			return s, err
		}
		s.lookups = append(s.lookups, l)
	}
	return s, rows.Err()
}

// standing are the names of places that weren't replaced or taken back since. One takes the
// place of another if it has the same middle, see giveName.
func (s spots) standing() (names []spotName) {
	var seen []place
	for _, n := range s.names {
		at := place{Latitude: n.Latitude, Longitude: n.Longitude}
		if n.first != 0 || slices.Contains(seen, at) {
			continue
		}
		seen = append(seen, at)
		if n.name != "" {
			names = append(names, n)
		}
	}
	return names
}

// named is the name of the place that at is in: the smallest one, as a shop is within a mall.
func (s spots) named(at place) *spotName {
	var best *spotName
	for _, n := range s.standing() {
		if n.metersFrom(at) <= n.meters && (best == nil || cmp.Or(cmp.Compare(n.meters, best.meters), cmp.Compare(n.metersFrom(at), best.metersFrom(at))) < 0) {
			best = &n
		}
	}
	return best
}

// looked is the lookup of a place that was nearest in time.
func (s spots) looked(at place) *spotLookup {
	var best *spotLookup
	apart := func(l *spotLookup) int64 { return max(l.Seen-at.Seen, at.Seen-l.Seen) }
	for i := range s.lookups {
		if l := &s.lookups[i]; l.metersFrom(at) <= sameSpot && (best == nil || apart(l) < apart(best)) {
			best = l
		}
	}
	return best
}

func metersTo(at place, b connect.Business) float64 {
	return at.metersFrom(place{Latitude: b.Latitude, Longitude: b.Longitude})
}

// of is what a visit was to, without a name if that isn't known.
func (s spots) of(v visit) label {
	var around []connect.Business
	if l := s.looked(v.middle); l != nil {
		around = slices.Clone(l.found)
		slices.SortStableFunc(around, func(a, b connect.Business) int { return cmp.Compare(metersTo(v.middle, a), metersTo(v.middle, b)) })
	}
	said := func(name, kind string) label {
		for _, b := range around {
			if kind == "" && strings.Contains(strings.ToLower(b.Name), strings.ToLower(name)) {
				kind = b.Kind
			}
		}
		return label{name: name, kind: kind, sure: true}
	}
	for _, n := range s.names {
		if n.first != 0 && n.first <= v.last.Seen && n.last >= v.first.Seen && n.metersFrom(v.middle) <= n.meters {
			if n.name == "" {
				break
			}
			return said(n.name, n.kind)
		}
	}
	if n := s.named(v.middle); n != nil {
		return said(n.name, n.kind)
	}
	if !v.stay() {
		return label{}
	}
	street, _, _ := strings.Cut(v.middle.Address, ", ")
	var at, beside []connect.Business
	for _, b := range around {
		if street != "" && (strings.EqualFold(b.Address, street) || strings.EqualFold(b.Name, street)) {
			at = append(at, b)
		} else if metersTo(v.middle, b) <= besideSpot {
			beside = append(beside, b)
		}
	}
	sure := len(at) == 1
	if len(at) == 0 {
		at = beside
	}
	if len(at) == 0 {
		return label{}
	}
	l := label{name: at[0].Name, kind: at[0].Kind, sure: sure}
	for _, b := range at[1:min(len(at), 4)] {
		l.others = append(l.others, b.Name)
	}
	return l
}

func (l label) String() string {
	text := l.name
	if l.kind != "" && !strings.EqualFold(l.kind, l.name) {
		text += " (" + l.kind + ")"
	}
	if !l.sure {
		text = "probably " + text
	}
	if len(l.others) > 0 {
		text += ", or else " + strings.Join(l.others, " or ")
	}
	return text
}

// nameStays has the connector look up what is where the owner stayed, for as long as Dingo
// runs. That is once for each place in half a year.
func (d *dingo) nameStays(nearby func(latitude, longitude float64) ([]connect.Business, error)) {
	defer caught()
	for from, wait := time.UnixMilli(0), time.Minute; ; {
		time.Sleep(wait)
		wait = nameEvery
		if d.places.off() {
			continue
		}
		now := time.Now()
		n, err := d.places.lookUp(from, now, nearby)
		if n > 0 {
			log.Printf("looked up what is at %d place(s)", n)
		}
		if err != nil {
			log.Printf("looking up what is at a place: %v", err)
			wait = lookAfterBad
			continue
		}
		from = now.Add(-24 * time.Hour)
	}
}

// lookUp does that for the stays between two times, and returns how many it did.
func (h *places) lookUp(from, to time.Time, nearby func(latitude, longitude float64) ([]connect.Business, error)) (n int, err error) {
	found, err := h.between(from, to)
	if err != nil {
		return 0, err
	}
	known, err := h.spots()
	if err != nil {
		return 0, err
	}
	for _, v := range visits(found) {
		if l := known.looked(v.middle); !v.stay() || l != nil && l.Seen > v.last.Seen-lookAgain.Milliseconds() {
			continue
		}
		if n > 0 {
			time.Sleep(2 * time.Second)
		}
		around, err := nearby(v.middle.Latitude, v.middle.Longitude)
		if err != nil {
			return n, err
		}
		if around == nil {
			around = []connect.Business{}
		}
		b, err := json.Marshal(around)
		if err != nil {
			return n, err
		}
		l := spotLookup{place: place{Seen: time.Now().UnixMilli(), Latitude: v.middle.Latitude, Longitude: v.middle.Longitude}, found: around}
		if _, err := h.db.Exec(`INSERT INTO lookups VALUES (?, ?, ?, ?)`, l.Seen, l.Latitude, l.Longitude, string(b)); err != nil {
			return n, err
		}
		known.lookups = append(known.lookups, l)
		n++
	}
	return n, nil
}

// visitAt is where they were at a time, as of wall.
func (h *places) visitAt(when time.Time) (v visit, err error) {
	found, err := h.betweenClocks(when.Add(-24*time.Hour), when.Add(24*time.Hour))
	if err != nil {
		return v, err
	}
	problem := errors.New("there is no report from around then")
	for _, v := range visits(found) {
		first, last := wall(v.first.local()).Truncate(time.Minute), wall(v.last.local())
		if !when.Before(first) && !when.After(last) {
			return v, nil
		}
		if apart := max(first.Sub(when), when.Sub(last)); apart < 20*time.Minute { // as far as reports are apart
			problem = fmt.Errorf("that is between places. If it was this one, give a time within it: %s", v.text("15:04", label{}))
		}
	}
	return v, problem
}

// giveName is the command that names a place for good.
func (h *places) giveName(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(`that takes a name, like: places name "the gym"`)
	}
	n := spotName{name: strings.TrimSpace(args[0]), meters: nameAround}
	var at *place
	for _, a := range args[1:] {
		north, east, two := strings.Cut(a, ",")
		if meters, err := strconv.ParseFloat(a, 64); err == nil {
			if meters < 10 || meters > 2000 {
				return errors.New("the meters around it have to be from 10 to 2000")
			}
			n.meters = meters
		} else if two {
			latitude, err := strconv.ParseFloat(strings.TrimSpace(north), 64)
			longitude, err2 := strconv.ParseFloat(strings.TrimSpace(east), 64)
			if err != nil || err2 != nil || latitude < -90 || latitude > 90 || longitude < -180 || longitude > 180 {
				return fmt.Errorf("%q is no latitude and longitude", a)
			}
			at = &place{Latitude: latitude, Longitude: longitude}
		} else {
			when, err := placeTime(a, false)
			if err != nil {
				return err
			}
			v, err := h.visitAt(when)
			if err != nil {
				return err
			}
			at = &v.middle
		}
	}
	if at == nil {
		found, err := h.between(time.Now().Add(-24*time.Hour), time.Now().Add(time.Hour))
		if err != nil {
			return err
		}
		all := visits(found)
		if len(all) == 0 {
			return errors.New("there is no report from today: give coordinates or a time")
		}
		v := all[len(all)-1]
		at = &v.middle
		fmt.Fprintf(out, "The last report is %s old.\n", max(time.Since(v.last.time()), 0).Round(time.Minute))
	}
	known, err := h.spots()
	if err != nil {
		return err
	}
	n.place = place{Latitude: at.Latitude, Longitude: at.Longitude, Address: at.Address}
	was := known.named(*at)
	if was != nil && (n.name == "" || was.metersFrom(*at) <= sameSpot) {
		n.Latitude, n.Longitude = was.Latitude, was.Longitude // which replaces it
	}
	if n.name == "" && was == nil {
		return errors.New("there is no name to take back there")
	}
	if err := h.addName(n); err != nil {
		return err
	}
	where := fmt.Sprintf("%.5f, %.5f", n.Latitude, n.Longitude)
	if n.Address != "" {
		where = n.Address + " (" + where + ")"
	}
	if n.name == "" {
		fmt.Fprintf(out, "%s is no longer the name of %s.\n", was.name, where)
		return nil
	}
	fmt.Fprintf(out, "%s is now the name of %s, %.0f meters around.\n", n.name, where, n.meters)
	return nil
}

// nameVisit is the command that says what one stay was.
func (h *places) nameVisit(args []string, out io.Writer) error {
	if len(args) < 2 || len(args) > 3 {
		return errors.New(`that takes a name and a time, like: places was "Corner Cafe" "2026-12-31 14:00" cafe`)
	}
	when, err := placeTime(args[1], false)
	if err != nil {
		return err
	}
	v, err := h.visitAt(when)
	if err != nil {
		return err
	}
	n := spotName{place: v.middle, meters: samePlace, name: strings.TrimSpace(args[0]), first: v.first.Seen, last: v.last.Seen}
	if len(args) == 3 {
		n.kind = strings.ToLower(strings.TrimSpace(args[2]))
	}
	if err := h.addName(n); err != nil {
		return err
	}
	known, err := h.spots()
	if err != nil {
		return err
	}
	fmt.Fprintln(out, v.text("15:04", known.of(v)))
	return nil
}

func (h *places) addName(n spotName) error {
	_, err := h.db.Exec(`INSERT INTO names VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, time.Now().UnixMilli(), n.Latitude, n.Longitude, n.meters, n.name, n.kind, n.first, n.last)
	return err
}

func (h *places) listNames(out io.Writer) error {
	known, err := h.spots()
	if err != nil {
		return err
	}
	names := known.standing()
	if len(names) == 0 {
		fmt.Fprintln(out, "No place has a name yet.")
	}
	for _, n := range names {
		fmt.Fprintf(out, "%s, %.5f, %.5f, %.0f meters around\n", n.name, n.Latitude, n.Longitude, n.meters)
	}
	return nil
}
