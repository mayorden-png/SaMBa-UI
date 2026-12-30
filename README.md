# HomeServer — SaMBa UI

Самостоятельная русскоязычная панель управления существующей Samba4 в Entware. Пользователи, ресурсы, права, файловый менеджер, мониторинг, журнал, архивы и обновления. Номер программы задаёт [VERSION](internal/homeserver/VERSION). Настройки панели и учётные записи SMB раздельны.

**Локальный кандидат для стенда.** До проверки на оборудовании не применять к рабочей установке. Доступ администратора даёт возможность менять права и файлы. Используйте изолированный сегмент и HTTPS.

## Как выглядит панель

<details>
<summary>Показать скриншоты на ПК и iPhone</summary>

Скриншоты SaMBa UI 2.3.5 с демонстрационными данными. Нажмите на изображение, чтобы открыть его в полном размере.

| ПК · светлая тема | ПК · тёмная тема |
|:---:|:---:|
| [![Обзор на ПК в светлой теме](docs/screenshots/desktop-light.png)](docs/screenshots/desktop-light.png) | [![Обзор на ПК в тёмной теме](docs/screenshots/desktop-dark.png)](docs/screenshots/desktop-dark.png) |

| iPhone · светлая тема | iPhone · тёмная тема |
|:---:|:---:|
| [![Первый экран на iPhone в светлой теме](docs/screenshots/iphone-light-viewport.png)](docs/screenshots/iphone-light.png) | [![Первый экран на iPhone в тёмной теме](docs/screenshots/iphone-dark-viewport.png)](docs/screenshots/iphone-dark.png) |
| [Вся страница](docs/screenshots/iphone-light.png) | [Вся страница](docs/screenshots/iphone-dark.png) |

### Система и активность приложений

| ПК | iPhone |
|:---:|:---:|
| [<img src="docs/screenshots/desktop-system-dark.png" alt="Система и активность приложений на ПК" width="760">](docs/screenshots/desktop-system-dark.png) | [<img src="docs/screenshots/iphone-system-dark.png" alt="Система и активность приложений на iPhone" width="190">](docs/screenshots/iphone-system-dark.png) |

### Накопители

| ПК | iPhone |
|:---:|:---:|
| [<img src="docs/screenshots/desktop-storage-light.png" alt="Накопители на ПК" width="760">](docs/screenshots/desktop-storage-light.png) | [<img src="docs/screenshots/iphone-storage-light.png" alt="Накопители на iPhone" width="190">](docs/screenshots/iphone-storage-light.png) |

### Журнал событий

| ПК | iPhone |
|:---:|:---:|
| [<img src="docs/screenshots/desktop-journal-dark.png" alt="Журнал событий на ПК" width="760">](docs/screenshots/desktop-journal-dark.png) | [<img src="docs/screenshots/iphone-journal-dark.png" alt="Журнал событий на iPhone" width="190">](docs/screenshots/iphone-journal-dark.png) |

</details>

## Документация

- [Установка и первый вход](INSTALL.md) · [совместимость](COMPATIBILITY.md) · [переход со старой установки](MIGRATION.md)
- [Восстановление](RECOVERY.md) · [изменения](CHANGELOG.md) · [испытания](ROADMAP_2.3.0.md) · [сборка](DEVELOPMENT.md)

Настройки → О программе содержит историю и ссылку на соответствующие исходники. Сборка включает source.zip с кодом, зависимостями и средствами сборки. Предоставляйте его вместе с изменённой программой и сохраняйте сетевую выдачу исходников. Лицензия GNU AGPL версии 3 или более поздней. См. [LICENSE](LICENSE) и [NOTICE](NOTICE). Изменения HomeServer для переносимого выпуска описаны в CHANGELOG.md.
