package main

import (
	"database/sql"
	"strings"
)

// CrewMandate is the run-level authorization scope (P3): restricts the usable Policy, project directory, budget, and expiry.
type CrewMandate struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	PolicyID    string  `json:"policyId,omitempty"`
	Root        string  `json:"root,omitempty"`
	MaxCostUSD  float64 `json:"maxCostUsd,omitempty"`
	MaxTokens   int     `json:"maxTokens,omitempty"`
	MaxMinutes  int     `json:"maxMinutes,omitempty"`
	ExpiresAt   int64   `json:"expiresAt,omitempty"`
	Enabled     bool    `json:"enabled"`
	CreatedAt   int64   `json:"createdAt,omitempty"`
	UpdatedAt   int64   `json:"updatedAt,omitempty"`
}

func (s *crewStore) GetMandate(id string) (*CrewMandate, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	var m CrewMandate
	var enabled int
	err := s.db.QueryRow(
		`SELECT id,name,policy_id,root,max_cost_usd,max_tokens,max_minutes,expires_at,enabled,created_at,updated_at
		 FROM crew_mandates WHERE id=?`, strings.TrimSpace(id),
	).Scan(
		&m.ID, &m.Name, &m.PolicyID, &m.Root, &m.MaxCostUSD, &m.MaxTokens,
		&m.MaxMinutes, &m.ExpiresAt, &enabled, &m.CreatedAt, &m.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	m.Enabled = enabled != 0
	return &m, nil
}
