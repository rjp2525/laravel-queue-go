<?php

namespace App\Jobs;

use App\Support\Recorder;
use Illuminate\Contracts\Queue\ShouldQueue;
use Illuminate\Foundation\Queue\Queueable;

class NestedJob implements ShouldQueue
{
    use Queueable;

    public function __construct(public array $payload) {}

    public function handle(): void
    {
        Recorder::record('nested', ['payload' => $this->payload, 'serialized' => serialize($this->payload)]);
    }
}
