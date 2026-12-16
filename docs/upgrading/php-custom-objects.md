# `Serializable` objects, dates and collections

**Breaking:** a little. Encoding a decoded `C:` object now writes it back as `C:` with its payload. It used to come out as an empty `O:` object, which lost the data.

## What changed

- An object written by a class that implements PHP's `Serializable` interface (the `C:` format) now has `obj.Serializable` set. `Data` is the payload exactly as PHP wrote it. `Value` is that payload decoded when it's a serialized PHP value, which it is for most classes because they call `serialize()` inside `serialize()`. Like PHP, references in the payload can point to values outside it.
- `Encode` writes such an object back as `C:` with the same bytes.
- `phpserialize.AsTime` reads `Carbon`, `CarbonImmutable`, `DateTime` and `DateTimeImmutable` objects as a `time.Time`. `phpserialize.TimeObject` builds one to send to PHP.
- `phpserialize.AsCollection` returns the items of an `Illuminate\Support\Collection` or an Eloquent collection.

## What you need to do

Nothing, unless you relied on a `C:` object encoding as an empty object. If you parsed dates or collections by hand, you can switch to the helpers:

```go
at, ok := phpserialize.AsTime(job.Data().Properties["sendAt"])
items := phpserialize.AsCollection(job.Data().Properties["lines"])
```
