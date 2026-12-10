# phpserialize: private and protected properties survive a round trip

**Breaking:** no API changes. `Encode` output changes for objects that came from `Decode`.

## What changed

`Decode` strips PHP's name mangling, so a private `$key` on `App\Jobs\Job` shows up as `Properties["key"]`. That part stays the same. But `Encode` used to write every property back as public. PHP then left the real private property at its default and added a public one next to it, which PHP 8.2 and later also flags as a deprecated dynamic property.

Objects now remember the mangled names they were decoded with, and `Encode` writes them back. Anything you add to `Properties` yourself is still public. Objects you build with `&phpserialize.Object{...}` behave as before.

This matters whenever Go re-dispatches a command it decoded, such as continuing a Laravel chain from a Go handler.

## What you need to do

Nothing. If you worked around this by writing `"\x00*\x00name"` keys into decoded objects, those keys now sit next to the remembered ones. Drop the workaround.
