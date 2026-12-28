---

title: Basic Commands
description: "Commands for while you are in the room: check your time (!info) and seat (!seat), change your task (!change), extend your stay (!more) and order (!order)."
sidebar_position: 2
---

## !info

### Display work history

```
!info
```

The Bot will tell you your total work time, the current day's total work time, and your streak.

The streak is the number of days in a row you have come to the work room. Being in the room even once during a day (Japan time) counts for that day.

### Detailed option `d`

```
!info d
```

You can check the following additional information:

- Default work time
- Favorite color
- Registration date for the online work room

## !seat

### Display seat information

```
!seat
```

The Bot will tell you the following information about the seat you're currently sitting at:

- Current seat number
- Time elapsed since entering the room
- Working time since entering the room (excluding break mode time)
- Remaining time until automatic exit

### Detailed option `d`

```
!seat d
```

Additionally, you can check how much time you've recently spent in your current seat.

## !change

Change your work name or entry time.
This command can only be used while you're in the room.
You need to specify at least one option.

If you're in break mode, you can still change the work name and break time.

### Change work name

You can change your work name with the `work` or `w` option.

```text title="Example: Change work name to English."
!change work English
```

```text title="Example: Change work name to Physics."
!change w Physics
```

:::tip
You can omit the `work` option name.

```text title="Example: Study for a qualification exam."
!change qualification exam
```

However, when removing the work name, the `work` option cannot be omitted.

```text title="Example: Remove work name."
!change work
```

When removing the work name, the [`!clear` command](#clear) is recommended.
:::

:::tip
You can also use `!work` instead of `!change`.

```text title="Example: Change work name to English."
!work English
```

:::info
`!work` is a command with the same meaning as `!in`.
If you use it while in a members-only seat, you will be moved to a general seat. To change your work name without moving, use `!change` or `/work` instead.
:::

### Change entry time

You can change your entry time with the `min` or `m` option.

```text title="Example: Change entry time to 40 minutes. If 10 minutes have already passed since entering, the automatic exit time will be set to 30 minutes later (= 40 minutes after entry time)."
!change min 40
```

```text title="Example: Remove work name and change entry time to 5 minutes. For example, if 3 minutes have passed since entry, the automatic exit time will be set to 2 minutes later (= 5 minutes after entry time)."
!change w m 5
```

:::info
If you've already been in the room longer than the specified time, the automatic exit time won't change.
:::

:::info
In break mode, this changes your break time instead of your entry time. The break cannot be set to end later than your automatic exit time.
:::

## !clear

### Remove work name

```text
!clear
```

:::info
You can also use `!clr` as an abbreviation for `!clear`.

```text
!clr
```
:::

## !more

### Extend automatic exit time

Extend your work time.
Specifically, this extends the scheduled automatic exit time.
You can extend the automatic exit time up to 360 minutes from the current time when using this command.

For example, if the scheduled automatic exit time was 30 minutes from now when you use the command, using `!more min 30` would extend the scheduled automatic exit time by another 30 minutes, making it 60 minutes from now.

```text title="Example: Extend by 100 minutes."
!more 100
```

:::warning
This doesn't mean "automatically exit after ~ minutes from now," but rather "extend the scheduled automatic exit time by ~ minutes."
:::

:::info
During break mode, this extends your break time instead of your scheduled automatic exit time. The automatic exit time is extended only if the break would end after it, and only until the end of the break.
:::

:::tip
If no option is specified, the maximum extension time will be applied.

```text title="Example: Apply maximum extension time."
!more
```

:::

:::info
Not only `!more`, but `!okawari` can also be used as the same command. Use whichever you prefer.
:::

## !order

### Order menu items

Choose your favorite item from the menu on screen and order it with this command. Orders are just for fun and free of charge.
The ordered item is displayed next to your name at your seat on screen. It stays there during break mode, until you remove it or leave the room.

```text title="Example: Order item 3"
!order 3
```

:::warning
There is a limit to how many times you can order per day.
:::

:::info
YouTube members can order without limits.
:::

### Remove ordered items

If you want to remove the item displayed at your seat, specify `-` (hyphen) instead of a number.

```text
!order -
```
