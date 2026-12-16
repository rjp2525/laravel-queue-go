<?php

namespace App\Jobs;

use App\Models\User;
use App\Support\Recorder;
use Illuminate\Contracts\Queue\ShouldQueue;
use Illuminate\Database\Eloquent\Collection;
use Illuminate\Foundation\Queue\Queueable;
use Illuminate\Queue\SerializesModels;

class ModelJob implements ShouldQueue
{
    use Queueable, SerializesModels;

    public function __construct(public User $user, public Collection $users) {}

    public function handle(): void
    {
        Recorder::record('model', [
            'user' => [$this->user::class, $this->user->getKey()],
            'users' => [$this->users::class, $this->users->modelKeys()],
        ]);
    }
}
