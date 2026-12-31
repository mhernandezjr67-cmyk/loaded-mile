package door

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// SamplePerson is a made-up person, with the code their made-up phone shows now.
type SamplePerson struct {
	Email, Name, Jobs, Code string
}

// Sample fills an empty database with made-up agencies and people who can sign in
// with one password. It refuses to touch a database that holds anyone else.
func (d *Door) Sample(ctx context.Context, password string, agencies []Agency, people []Person) error {
	var others int
	if err := d.DB.QueryRow(ctx, "SELECT count(*) FROM people WHERE email NOT LIKE '%@sample.example'").Scan(&others); err != nil {
		return err
	}
	if others > 0 {
		return bad("sample", "This database holds people who are not samples. Use an empty one.")
	}
	for _, a := range agencies {
		if err := d.SaveAgency(ctx, "server", a); err != nil {
			return err
		}
	}
	stored := hashPassword(password)
	return d.in(ctx, func(tx pgx.Tx) error {
		for _, p := range people {
			t, err := tx.Exec(ctx, "INSERT INTO people (user_id, email, name, state, secret, added_at) VALUES ($1,$2,$3,'active',$4,$5) ON CONFLICT DO NOTHING", p.UserID, p.Email, p.Name, d.Keys.hide(newSecret(), p.UserID), d.Now())
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "UPDATE people SET password_hash = $2 WHERE user_id = $1 AND state = 'active'", p.UserID, stored); err != nil {
				return err
			}
			if t.RowsAffected() == 0 {
				continue
			}
			for _, g := range p.Grants {
				if _, err := tx.Exec(ctx, "INSERT INTO grants VALUES ($1,$2,$3,'server',$4)", p.UserID, g.Role, g.AgencyID, d.Now()); err != nil {
					return err
				}
			}
			for _, n := range p.Names {
				if _, err := tx.Exec(ctx, "INSERT INTO names VALUES ($1,$2,$3,$4)", p.UserID, n.Part, n.AgencyID, n.TheirID); err != nil {
					return err
				}
			}
			if err := logIn(ctx, tx, d.Now(), Line{UserID: "server", Part: "access", Action: "person_added", What: "Added the sample person " + p.Name + ": " + say(p.Grants)}); err != nil {
				return err
			}
		}
		return nil
	})
}

// SampleCodes shows what each made-up phone would show. Only sample people have one here.
func (d *Door) SampleCodes(ctx context.Context) ([]SamplePerson, error) {
	rows, _ := d.DB.Query(ctx, "SELECT user_id, email, name, secret, last_step, coalesce((SELECT string_agg(role || ' at ' || replace(agency_id, '*', 'every agency'), ', ') FROM grants g WHERE g.user_id = p.user_id), '') FROM people p WHERE state = 'active' AND email LIKE '%@sample.example' ORDER BY added_at, user_id")
	type one struct {
		ID, Email, Name string
		Secret          []byte
		Last            int64
		Jobs            string
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[one])
	if err != nil {
		return nil, err
	}
	out := []SamplePerson{}
	for _, p := range list {
		s, err := d.Keys.show(p.Secret, p.ID)
		if err != nil {
			return nil, err
		}
		step := d.Now().Unix() / 30
		if p.Last >= step { // a code works once, so show the next one
			step = p.Last + 1
		}
		code := TOTP(s, step)
		if step > d.Now().Add(30*time.Second).Unix()/30 {
			code = "wait a moment"
		}
		out = append(out, SamplePerson{p.Email, p.Name, strings.ReplaceAll(p.Jobs, "_", " "), code})
	}
	return out, nil
}
