<?php
namespace App\Models;

/**
 * Account lifecycle status.
 */
enum Status: string {
    case Pending = 'pending';
    case Active = 'active';
    case Disabled = 'disabled';
}
