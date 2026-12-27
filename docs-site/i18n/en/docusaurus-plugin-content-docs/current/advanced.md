---

title: Advanced Commands
description: "Take a break (!break), get back to work (!resume), set your favorite work time or color (!my), and contact the admin (!report)."
sidebar_position: 3
---

## !my

You can set your favorite settings for each user.
Currently supported settings are:

- Change/reset your favorite work time (default work time)
- Set/reset your favorite color

You need to specify at least one option.

:::info
Rank points (RP) and rank display (`!rank`, `!my rank on/off`) have ended. Your seat color changes with your total work time, and you get one ★ for every 1000 hours.
:::

### Set favorite work time

You can specify your favorite work time (default work time) in minutes with the `min` option.

With this setting, when you use the [`!in` command](/docs/essential#in), you will automatically enter with the [`min` option](/docs/essential#min-option) applied.

```text title="Example: Set favorite work time to 60 minutes."
!my min 60
```

```text title="Example: Reset favorite work time."
!my min
```

### Set favorite color

You can specify your favorite color with the `color` option.
Available color names can be found [here](https://youtube-study-space.notion.site/f4366038a5de4fe1957bfbfa93fd1ebb?v=4dcfe9a135d54615a84083b9dd3d7f5f).

You can set your [favorite color](https://youtube-study-space.notion.site/3fc22ea1b4214b3f976b03331c51d113).

```text title="Example: Set favorite color to アクアマリン."
!my color アクアマリン
```

```text title="Example: Reset favorite color."
!my color
```

:::info
Color names must be entered in Japanese, exactly as they appear in the list (for example, `アクアマリン`).
:::

:::info
Your favorite color is applied to your seat color only once your total work time reaches 1000 hours. If you set it before then, your choice is still saved.
:::

## !break

### Take a break

```
!break
```

Enter break mode while in the room.
This cannot be used if you're not in the room.
Your work name is kept unchanged while you're in break mode.

:::warning
You cannot enter break mode during the first few minutes after entering the room or during the first few minutes after ending a break.
:::

:::warning
Break mode time is not added to your total work time.
:::

:::info
The Pomodoro timer on the screen may also display "Break", but this is not related to break mode. It is also not related to your total work time.
:::

:::info
`!rest` and `!chill` can also be used as commands with the same meaning as `!break`. Use whichever you prefer.
:::

### Additional option `min`

You can specify break time in minutes with the `min` option.

```text title="Example: Take a 20-minute break. After 20 minutes, break mode will automatically end and work will resume."
!break min 20
```

You can also omit `min` and give just the number. The following two are equivalent.

```text title="Example: Both take a 20-minute break."
!break 20
!break min 20
```

:::info
Adding an option that cannot be used with a break, such as `!break 20 work walk`, or specifying the time twice, such as `!break 20 min 30`, results in an error.
:::

## !resume

### Resume work

```
!resume
```

Resume work from break mode.
This can only be used when in break mode.
You can also change your work name at the same time, as in `!resume English`.

Break mode will automatically end after the specified time, but if you want to return to work earlier, you can use this command to immediately resume work.

## !report

### Contact the admin and moderators

```text title="Example: Report spam in the chat."
!report Someone keeps spamming the chat
```

If something is wrong, you can send a message to the admin and moderators. You can use this even if you have not entered the room.
Put a space after `!report`, then write what you want to tell them.
When you report someone's chat message or work name, please don't repeat what they wrote. Just tell us what happened and, if you know it, their seat number.

:::warning
Your message also appears in the live chat as you typed it, so everyone can see it. Do not include personal information or anything you want to keep private.
:::
