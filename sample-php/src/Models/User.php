<?php
namespace App\Models;

/**
 * Domain user model.
 */
class User extends BaseEntity {
    public function __construct(
        public readonly string $id,
        public readonly string $name,
        public Status $status = Status::Active,
    ) {}

    /**
     * Returns the user's identifier.
     */
    public function id(): string {
        return $this->id;
    }

    /**
     * Build a greeting message for this user.
     */
    public function greet(string $prefix = 'Hello', bool $excited = false): string {
        $suffix = $excited ? '!' : '.';
        return $prefix . ', ' . $this->name . $suffix;
    }

    public static function guest(): self {
        return new self('guest', 'Guest', Status::Pending);
    }
}
