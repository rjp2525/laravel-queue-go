<?php

namespace App\Jobs;

use App\Support\Recorder;
use Illuminate\Contracts\Queue\ShouldQueue;
use Illuminate\Foundation\Queue\Queueable;

class SimpleJob implements ShouldQueue
{
    use Queueable;

    public function __construct(public string $message, public int $count, public bool $flag = true, public ?string $missing = null) {}

    public function handle(): void
    {
        Recorder::record('simple', ['message' => $this->message, 'count' => $this->count, 'flag' => $this->flag, 'missing' => $this->missing]);
    }
}
