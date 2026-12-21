// Package modality defines the common track kind used by the offline
// compiler and the live media window.
package modality

type Kind uint8

const (
	Text Kind = iota + 1
	Image
	Audio
	Video
)
