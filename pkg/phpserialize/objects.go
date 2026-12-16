package phpserialize

import "time"

const (
	CollectionClass         = `Illuminate\Support\Collection`
	EloquentCollectionClass = `Illuminate\Database\Eloquent\Collection`

	phpDateLayout = "2006-01-02 15:04:05.000000"
)

// AsTime reads a DateTime, DateTimeImmutable or Carbon object (any class PHP
// serializes with date, timezone_type and timezone) as a time.Time in its own
// zone. It reports false for anything else.
func AsTime(v any) (time.Time, bool) {
	obj, ok := v.(*Object)
	if !ok {
		return time.Time{}, false
	}
	zone := GetString(obj, "timezone")
	var loc *time.Location
	switch GetInt(obj, "timezone_type") {
	case 1: // an offset such as "+05:30"
		t, err := time.Parse("-07:00", zone)
		if err != nil {
			return time.Time{}, false
		}
		_, offset := t.Zone()
		loc = time.FixedZone(zone, offset)
	case 2, 3: // an abbreviation such as "EST" or an identifier such as "Europe/Paris"
		// shortcut: abbreviations only resolve when Go's tz database has a zone by that name (EST does, EDT doesn't). Add a table if jobs carry others.
		var err error
		if loc, err = time.LoadLocation(zone); err != nil {
			return time.Time{}, false
		}
	default:
		return time.Time{}, false
	}
	t, err := time.ParseInLocation(phpDateLayout, GetString(obj, "date"), loc)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// TimeObject is t as a PHP date object of the given class, such as
// Carbon\CarbonImmutable or DateTime. A zone without an IANA name is written
// as its offset.
func TimeObject(className string, t time.Time) *Object {
	zone, zoneType := t.Location().String(), int64(3)
	if _, err := time.LoadLocation(zone); err != nil || zone == "Local" {
		zone, zoneType = t.Format("-07:00"), 1
	}
	return &Object{ClassName: className, Properties: map[string]any{
		"date":          t.Format(phpDateLayout),
		"timezone_type": zoneType,
		"timezone":      zone,
	}}
}

// AsCollection returns the items of an Illuminate\Support\Collection or an
// Eloquent collection, or nil for anything else. A job that uses
// SerializesModels stores Eloquent collections as a ModelIdentifier instead.
func AsCollection(v any) *Array {
	obj, ok := v.(*Object)
	if !ok || (obj.ClassName != CollectionClass && obj.ClassName != EloquentCollectionClass) {
		return nil
	}
	items, _ := obj.Properties["items"].(*Array)
	return items
}
