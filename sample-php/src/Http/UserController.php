<?php
declare(strict_types=1);

namespace App\Http;

use App\Models\Status;
use App\Models\User;

class UserController {
    public function show(User $user): string {
        $user->guest();
        $status = Status::tryFrom('active') ?? Status::Pending;
        // Status::Pending;
        $guest = User::guest();
        $ok = str_contains($user->greet(excited: true), '!');
        if ($ok && $status === Status::Active) {
            return $user->greet('Welcome', true);
        }
        return $guest->name;
    }
}
