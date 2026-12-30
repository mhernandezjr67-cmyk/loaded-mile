package main

import "loadedmile/learning/desk"

// Learning is what the page calls to predict denials, find lost money and manage
// rules. It keeps nothing: the page holds the rule book with the rest of its saved work.
type Learning struct{}

func (Learning) Look(book, rules string) (string, error) { return desk.Text(desk.Look(book, rules)) }

func (Learning) Approve(rules, id, by, on string) (string, error) {
	return desk.Text(desk.Change(rules, id, by, on, "", true))
}

func (Learning) Close(rules, id, by, on, why string) (string, error) {
	return desk.Text(desk.Change(rules, id, by, on, why, false))
}
