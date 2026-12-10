<?php

namespace App\Jobs;

use App\Support\Recorder;
use Illuminate\Contracts\Queue\ShouldQueue;
use Illuminate\Foundation\Queue\Queueable;
use RuntimeException;

class FlakyJob implements ShouldQueue
{
    use Queueable;

    public int $tries = 3;

    public function __construct(public string $key) {}

    public function handle(): void
    {
        if ($this->attempts() < 2) {
            throw new RuntimeException('first attempt fails');
        }
        Recorder::record('flaky', ['key' => $this->key, 'attempts' => $this->attempts()]);
    }
}
