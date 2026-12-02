// Package service holds cryo's business logic between the controllers and the repository layer: what a
// backup needs per type, when it runs, which objects may be deleted and when to alert. Every service
// declares the narrow interfaces it consumes (DES-004); main wires the implementations (ARC-006).
package service
