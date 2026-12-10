<?php

namespace App\Jobs;

use App\Enums\Size;
use App\Enums\Status;
use App\Support\Address;
use App\Support\Recorder;
use Illuminate\Contracts\Queue\ShouldQueue;
use Illuminate\Foundation\Queue\Queueable;

class ObjectJob implements ShouldQueue
{
    use Queueable;

    protected string $note = 'protected';

    private float $ratio = 0.0;

    public function __construct(public Address $address, public Status $status, public Size $size, float $ratio = 0.0)
    {
        $this->ratio = $ratio;
        $this->note = "from constructor";
    }

    public function handle(): void
    {
        Recorder::record('object', [
            'address' => $this->address->toArray(),
            'status' => $this->status->value,
            'size' => $this->size->name,
            'note' => $this->note,
            'ratio' => $this->ratio,
        ]);
    }
}
