// Package model provides common fields for persistent records.
package model

import "time"

// Timestamps holds the creation and last update times of a record.
// GORM maintains both fields using its configured clock. Use a UTC clock
// when writing records and convert timestamps to UTC when building responses.
type Timestamps struct {
	CreatedAt time.Time `gorm:"not null" json:"created_at"`
	UpdatedAt time.Time `gorm:"not null" json:"updated_at"`
}
