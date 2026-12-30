<?php
namespace App\Models;

/**
 * Base domain entity.
 */
abstract class BaseEntity {
    /**
     * Unique entity identifier.
     */
    abstract public function id(): string;
}
