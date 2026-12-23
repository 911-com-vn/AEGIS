# Pinned Open Factory Spec schemas (F15)

Nguồn: `github.com/warpdotdev/open-factory-spec`, nhánh `main`, commit `131a6e04ef01c287967a0470a55a9cf48b05b907` (ngày 2026-12-18), bản `SPEC.md` tự khai **v0.2.0**. Repo không có tag Git; pin bằng commit SHA.

Các file `*.schema.json` trong thư mục này là **nguyên văn** từ `schemas/` của nguồn ở commit trên. Bản sao `SPEC.md` và `LICENSE` (MIT) ở `docs/vendor/open-factory-spec/`. Không sửa nội dung schema trong F15; mọi nâng cấp là PR riêng (rủi ro §15 của design).

| File | sha256 |
|---|---|
| automation.schema.json | `89522fb0886861e26004b22a23eb92a5df3883c050ec94d7a5d8e8ac6ab27224` |
| benchmark-suite.schema.json | `e33fc1e0285d1647b41a851111d38237f71672ab731c2eb51afcabe297db8228` |
| benchmark-task.schema.json | `c1b4746c396abc77f00bf6d7065925dfc06b9d8b92fd3576c84de488ecd159c7` |
| common.schema.json | `e5cdc4afe10b01338bfb31b0d2f7479155bf660f2011f986f1b62698d7b7d9cb` |
| component-exports.schema.json | `6028d673a68baf7b094ebb4093516fd67f7aaad9bdd6fedba7e49a91ed1386f3` |
| factory.schema.json | `35a1481c3728e38fe1a992c96e1747617734665de0f481159f31d927e7d6566f` |
| import.schema.json | `fc3f08d0489bc09923f376a92c7d7dca3eaaa4fb6933662c8ef8fe4a6d6f0f63` |
| runner.schema.json | `d6e20f9edf7118477a1fe29b2b6ae6e4a21b5f293a0730971a0a2c3cbd2ec606` |
| scorer.schema.json | `99743180322765fb29278197bbcdff00376142a76ac8073533a48824a05a42d4` |
| settings.schema.json | `e1271a89ae2987b39c3ad5d199d0fb9422afc1fbf031607c05d84255a787114e` |
| webhook.schema.json | `35e284d85deaa48c15f4c5a5063e1b3df1d5cfa52b3c14834f74b1fb8908b2bc` |
| worker.schema.json | `22eedc037b23962d0a9cba5c6f4808b8d9f225da9e639e05b8abc77bfe822739` |
| `docs/vendor/open-factory-spec/SPEC.md` | `6ccdafb296767cab4deca7037a2e9a4bd54e7e09788d74c766788737b1c200e5` |

Dùng với `go:embed *.schema.json` trong `internal/factory/definition`. R7 (migration bất biến) không áp ở đây, nhưng file schema cũng không được sửa trong cùng PR triển khai F15.
