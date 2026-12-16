package phpserialize

import "strconv"

// Object is a PHP object. Properties is keyed by the bare property name.
// Decode remembers which properties were private or protected, so Encode
// writes them back the way PHP serialized them.
type Object struct {
	ClassName  string
	Properties map[string]any

	// Serializable is set for an object PHP wrote with the Serializable
	// interface (C:). Such an object has no Properties.
	Serializable *Serializable

	// mangled maps a bare name to PHP's "\0Class\0name" or "\0*\0name".
	mangled map[string]string
}

// Serializable is the payload of a C: object, the string its class's
// serialize() method returned. Encode writes Data back unchanged.
type Serializable struct {
	Data string
	// Value is Data decoded when Data is a single serialized PHP value, as it
	// is for classes that call serialize() inside serialize(). It is nil
	// otherwise.
	Value any
}

type Array struct {
	Keys   []any // int64 or string
	Values []any
}

func (a *Array) Len() int { return len(a.Keys) }

func (a *Array) IsSequential() bool {
	for i, k := range a.Keys {
		idx, ok := k.(int64)
		if !ok || idx != int64(i) {
			return false
		}
	}
	return true
}

func (a *Array) ToSlice() []any {
	if !a.IsSequential() {
		return nil
	}
	return a.Values
}

func (a *Array) ToMap() map[string]any {
	m := make(map[string]any, len(a.Keys))
	for i, k := range a.Keys {
		switch key := k.(type) {
		case string:
			m[key] = a.Values[i]
		case int64:
			m[strconv.FormatInt(key, 10)] = a.Values[i]
		}
	}
	return m
}

// Enum represents a PHP 8.1+ backed enum value.
// Serialized as E:{length}:"{ClassName:CaseName}";
type Enum struct {
	ClassName string
	CaseName  string
}

type Visibility int

const (
	Public Visibility = iota
	Protected
	Private
)

type PropertyInfo struct {
	Name       string
	Visibility Visibility
	ClassName  string // only set for Private
}
