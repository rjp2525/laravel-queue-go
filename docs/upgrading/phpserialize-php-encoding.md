# phpserialize: encode like php-src

**Breaking:** no API changes. `Encode` output changes for some floats and array keys, and it now returns an error for unsigned ints above `PHP_INT_MAX`.

## What changed

I checked the encoder against php-src (`ext/standard/var.c` and `zend_gcvt` in `Zend/zend_strtod.c`) and the local `php` binary. Three things didn't match.

- Floats are written the way `serialize()` writes them with `serialize_precision = -1`. Very large and very small values now use E notation, so `1e25` is `d:1.0E+25;` instead of `d:10000000000000000000000000;` and `0.00001` is `d:1.0E-5;` instead of `d:0.00001;`. PHP read the old form fine. The bytes just weren't the same as PHP's.
- Map keys that are decimal ints, such as `"1"` or `"-2"`, are written as int keys (`i:1;`). PHP turns them into ints on `unserialize()` anyway, so `serialize(unserialize($ours))` now gives back the same string. `"01"`, `"-0"` and object property names stay strings, as in PHP.
- `uint` and `uint64` values above `PHP_INT_MAX` return an error. PHP's `unserialize()` clamps them to `PHP_INT_MAX` with a warning, which silently changed the value.

## What you need to do

Nothing for most apps. If a test compares encoded output byte for byte, update the expected strings. If you encode `uint64` values that can go above `math.MaxInt64`, send them as strings instead.

The new `TestEncodeFloatAgainstPHP` test runs the encoder against your local `php` and skips when it isn't installed.
