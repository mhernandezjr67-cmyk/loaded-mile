package server

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/protocols/book"
)

// Person is somebody who works here.
type Person struct {
	StaffID    string `json:"staff_id"`
	Name       string `json:"name"`
	Level      string `json:"level"`
	Came       string `json:"came"`
	Active     bool   `json:"active"`
	InDispatch bool   `json:"in_dispatch"`
}

func (s *Server) people(ctx context.Context, q db, agency string) ([]Person, error) {
	rows, err := q.Query(ctx, `SELECT staff_id, name, level, to_char(came,'YYYY-MM-DD'), active, in_dispatch FROM protocols.people WHERE agency_id=$1 ORDER BY name, staff_id`, agency)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Person])
}

// SavePerson adds somebody that dispatch does not have, or changes what is known here.
func (s *Server) SavePerson(ctx context.Context, agency, who, id string, p Person) (string, error) {
	p.Name = clip(p.Name, 100)
	if !slices.Contains(book.Levels, p.Level) {
		return "", no(400, "bad_level", "This level is not in the list.")
	}
	if p.Came == "" {
		p.Came = s.today().Format(isoDay)
	}
	if _, err := s.day(p.Came); err != nil {
		return "", err
	}
	fresh := id == ""
	if fresh {
		if id = clip(p.StaffID, 60); id == "" {
			id = newID("STF")
		}
		if p.Name == "" {
			return "", no(400, "no_name", "A person needs a name.")
		}
	}
	return id, s.do(ctx, agency, who, "person", id, "", func(tx pgx.Tx) error {
		if fresh {
			got, err := tx.Exec(ctx, `INSERT INTO protocols.people (agency_id, staff_id, name, level, came, set_here) VALUES ($1,$2,$3,$4,$5,true) ON CONFLICT DO NOTHING`, agency, id, p.Name, p.Level, p.Came)
			if err == nil && got.RowsAffected() == 0 {
				return no(409, "taken", "Somebody has this staff ID already.")
			}
			return err
		}
		got, err := tx.Exec(ctx, `UPDATE protocols.people SET set_here=set_here OR level<>$3, level=$3, came=$4, active=$5, name=CASE WHEN in_dispatch OR $6='' THEN name ELSE $6 END WHERE agency_id=$1 AND staff_id=$2`, agency, id, p.Level, p.Came, p.Active, p.Name)
		if err == nil && got.RowsAffected() == 0 {
			return no(404, "no_person", "There is no such person.")
		}
		return err
	})
}

// reads tells who read which version when: version|staff.
func (s *Server) reads(ctx context.Context, q db, agency, staff string) (map[string]time.Time, error) {
	rows, err := q.Query(ctx, `SELECT version_id, staff_id, read_at FROM protocols.reads WHERE agency_id=$1 AND ($2='' OR staff_id=$2)`, agency, staff)
	if err != nil {
		return nil, err
	}
	out := map[string]time.Time{}
	var v, p string
	var at time.Time
	_, err = pgx.ForEachRow(rows, []any{&v, &p, &at}, func() error { out[v+"|"+p] = at; return nil })
	return out, err
}

// Entry is one document of the book as it counts on a day.
type Entry struct {
	Doc
	Version *Version   `json:"version"`
	Next    *Version   `json:"next"` // signed, and counts from a later day
	ReadAt  *time.Time `json:"read_at"`
	Due     string     `json:"read_by"` // empty when this person need not read it
}

// Book gives what counts on a day, and what comes. For a person it says what they still have to read.
func (s *Server) Book(ctx context.Context, agency, day, staff string) ([]Entry, error) {
	list, err := s.docs(ctx, s.DB, agency, "")
	if err != nil {
		return nil, err
	}
	set, _, err := s.settings(ctx, s.DB, agency)
	if err != nil {
		return nil, err
	}
	var me *Person
	var got map[string]time.Time
	if staff != "" {
		all, err := s.people(ctx, s.DB, agency)
		if err != nil {
			return nil, err
		}
		for i := range all {
			if all[i].StaffID == staff && all[i].Active {
				me = &all[i]
			}
		}
		if got, err = s.reads(ctx, s.DB, agency, staff); err != nil {
			return nil, err
		}
	}
	out := []Entry{}
	for _, d := range list {
		e := Entry{Doc: d}
		if v := d.on(day); v != nil {
			x := *v
			e.Version = &x
		}
		e.Next = d.next(day)
		e.Versions = nil
		if e.Version == nil && e.Next == nil {
			continue
		}
		v := e.Version // what this person has to read: what counts, or what is about to
		if e.Next != nil && e.Next.MustRead {
			v = e.Next
		}
		if v != nil && me != nil {
			if t, ok := got[v.VersionID+"|"+staff]; ok {
				e.ReadAt = &t
			}
			if v.MustRead && book.For(d.Levels, me.Level) {
				e.Due = s.due(v, *me, set)
			}
		}
		out = append(out, e)
	}
	return out, nil
}

// next is the first signed version that begins after a day.
func (d *Doc) next(day string) *Version {
	var out *Version
	for i, v := range d.Versions {
		if v.SignedAt != nil && v.From > day && (d.LastDay == "" || v.From <= d.LastDay) && (out == nil || v.From < out.From || v.From == out.From && v.Number > out.Number) {
			x := d.Versions[i]
			out = &x
		}
	}
	return out
}

func (s *Server) due(v *Version, p Person, set Settings) string {
	return book.Due(v.SignedAt.In(s.Zone).Format(isoDay), v.From, p.Came, set.Days)
}

// Read keeps that somebody read a version, and answered its questions right. by is that
// person, or a manager who holds a paper with their signature.
func (s *Server) Read(ctx context.Context, agency, by, version, staff string, answers []int, at time.Time, paper bool) error {
	if at.IsZero() || at.After(s.Now()) { // a phone with a clock that runs ahead
		at = s.Now()
	}
	return s.do(ctx, agency, "", "", "", "", func(tx pgx.Tx) error {
		_, v, err := s.ofVersion(ctx, tx, agency, version)
		if err != nil {
			return err
		}
		if v.SignedAt == nil {
			return no(409, "not_signed", "This version is not signed yet.")
		}
		var active bool
		err = tx.QueryRow(ctx, `SELECT active FROM protocols.people WHERE agency_id=$1 AND staff_id=$2`, agency, staff).Scan(&active)
		if errors.Is(err, pgx.ErrNoRows) {
			return no(404, "no_person", "There is no such person.")
		}
		if err != nil {
			return err
		}
		if at.Before(*v.SignedAt) {
			at = *v.SignedAt
		}
		if !paper {
			if len(answers) != len(v.Questions) {
				return no(400, "no_answers", "Answer every question.")
			}
			for i, q := range v.Questions {
				if answers[i] != q.Right {
					return no(400, "wrong_answer", "One answer is not right: %s", q.Ask)
				}
			}
		}
		got, err := tx.Exec(ctx, `INSERT INTO protocols.reads VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING`, version, agency, staff, at, s.Now(), by, paper)
		if err == nil && got.RowsAffected() > 0 && paper {
			err = s.event(ctx, tx, agency, by, "read_on_paper", staff, version)
		}
		return err
	})
}

// Readers says for everybody and every document whether it was read.
func (s *Server) Readers(ctx context.Context, agency string) (map[string]any, error) {
	list, err := s.docs(ctx, s.DB, agency, "")
	if err != nil {
		return nil, err
	}
	set, _, err := s.settings(ctx, s.DB, agency)
	if err != nil {
		return nil, err
	}
	all, err := s.people(ctx, s.DB, agency)
	if err != nil {
		return nil, err
	}
	got, err := s.reads(ctx, s.DB, agency, "")
	if err != nil {
		return nil, err
	}
	type cell struct {
		VersionID string     `json:"version_id"`
		StaffID   string     `json:"staff_id"`
		ReadAt    *time.Time `json:"read_at"`
		Due       string     `json:"read_by"`
		Late      bool       `json:"late"`
	}
	type head struct {
		DocID     string `json:"doc_id"`
		VersionID string `json:"version_id"`
		Section   string `json:"section"`
		Title     string `json:"title"`
		Number    int    `json:"number"`
		From      string `json:"from_date"`
		Asked     int    `json:"asked"`
		Read      int    `json:"read"`
		Late      int    `json:"late"`
	}
	today := s.today().Format(isoDay)
	heads, cells, folk := []head{}, []cell{}, []Person{}
	for _, p := range all {
		if p.Active {
			folk = append(folk, p)
		}
	}
	for _, d := range list {
		v := d.on(today)
		if n := d.next(today); n != nil && n.MustRead {
			v = n
		}
		if v == nil || !v.MustRead {
			continue
		}
		h := head{d.DocID, v.VersionID, d.Section, d.Title, v.Number, v.From, 0, 0, 0}
		for _, p := range folk {
			if !book.For(d.Levels, p.Level) {
				continue
			}
			c := cell{VersionID: v.VersionID, StaffID: p.StaffID, Due: s.due(v, p, set)}
			if t, ok := got[v.VersionID+"|"+p.StaffID]; ok {
				c.ReadAt = &t
				h.Read++
			} else if c.Late = c.Due < today; c.Late {
				h.Late++
			}
			h.Asked++
			cells = append(cells, c)
		}
		heads = append(heads, h)
	}
	return map[string]any{"documents": heads, "people": folk, "cells": cells, "today": today}, nil
}

// Desk says what waits for a manager or a medical director.
func (s *Server) Desk(ctx context.Context, agency, who string) (map[string]any, error) {
	list, err := s.docs(ctx, s.DB, agency, "")
	if err != nil {
		return nil, err
	}
	set, _, err := s.settings(ctx, s.DB, agency)
	if err != nil {
		return nil, err
	}
	r, err := s.Readers(ctx, agency)
	if err != nil {
		return nil, err
	}
	type item struct {
		Doc
		Version Version `json:"version"`
		Medical bool    `json:"medical"` // only a medical director signs it
	}
	today, soon := s.today().Format(isoDay), s.today().AddDate(0, 0, 30).Format(isoDay)
	drafts, reviews := []item{}, []item{}
	covered := map[string][]map[string]string{}
	for _, d := range list {
		slim := d
		slim.Versions = nil
		if v := d.draft(); v != nil {
			drafts = append(drafts, item{slim, *v, book.Medical(d.Kind)})
		}
		v := d.on(today)
		if v == nil {
			continue
		}
		if v.Review != "" && v.Review <= soon {
			reviews = append(reviews, item{slim, *v, book.Medical(d.Kind)})
		}
		if d.Subject != "" {
			covered[d.Subject] = append(covered[d.Subject], map[string]string{"doc_id": d.DocID, "title": d.Title})
		}
	}
	slices.SortStableFunc(reviews, func(a, b item) int {
		if a.Version.Review < b.Version.Review {
			return -1
		}
		return 1
	})
	var trouble string
	if err := s.DB.QueryRow(ctx, `SELECT trouble FROM protocols.agencies WHERE agency_id=$1`, agency).Scan(&trouble); err != nil {
		return nil, err
	}
	return map[string]any{"drafts": drafts, "reviews": reviews, "subjects": book.Subjects, "covered": covered, "readers": r, "settings": set, "documents": len(list), "trouble": trouble, "director": set.director(who) != nil}, nil
}
