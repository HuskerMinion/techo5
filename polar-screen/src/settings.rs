//! The daemon's settings message, put on the settings page.

use slint::{Color, Model, ModelRc, VecModel};

use crate::link::Settings;
use crate::{Main, SettingsAction, SettingsOption, SettingsRow};

/// A "#rrggbb" from the daemon; black when there is none.
fn color(hex: &str) -> Color {
    let value = u32::from_str_radix(hex.trim_start_matches('#'), 16).unwrap_or(0);
    let [_, red, green, blue] = value.to_be_bytes();
    Color::from_rgb_u8(red, green, blue)
}

fn list<T: Clone + 'static>(items: Vec<T>) -> ModelRc<T> {
    ModelRc::new(VecModel::from(items))
}

pub fn apply(ui: &Main, settings: &Settings) {
    let new_card = ui.get_category() != settings.cat || ui.get_settings_title() != settings.title.as_str();
    let new_list = ui.get_picker() != settings.picker.as_str();

    let categories = settings.categories.iter().map(|c| c.as_str().into()).collect();
    ui.set_categories(list(categories));
    ui.set_category(settings.cat);
    ui.set_settings_title(settings.title.as_str().into());
    ui.set_settings_blurb(settings.blurb.as_str().into());
    ui.set_settings_note(settings.note.as_str().into());
    let actions = settings
        .actions
        .iter()
        .map(|a| SettingsAction {
            id: a.id.as_str().into(),
            label: a.label.as_str().into(),
            danger: a.danger,
        })
        .collect();
    ui.set_settings_actions(list(actions));

    let rows: Vec<SettingsRow> = settings
        .rows
        .iter()
        .map(|r| SettingsRow {
            id: r.id.as_str().into(),
            label: r.label.as_str().into(),
            sub: r.sub.as_str().into(),
            kind: r.kind.as_str().into(),
            value: r.value.as_str().into(),
            on: r.on,
            button: r.button.as_str().into(),
            days: list((0..7).map(|day| r.days & (1 << day) != 0).collect()),
            swatches: list(r.swatches.iter().map(|s| color(s)).collect()),
            row_tap: r.row_tap,
            locked: r.locked,
        })
        .collect();
    // The same card keeps its list, row by row, so it stays where the finger left it.
    let shown = ui.get_settings_rows();
    if !new_card && shown.row_count() == rows.len() {
        for (i, row) in rows.into_iter().enumerate() {
            shown.set_row_data(i, row);
        }
    } else {
        ui.set_settings_rows(list(rows));
    }
    if new_card {
        ui.set_rows_offset(0.0);
    }

    let options = settings
        .options
        .iter()
        .map(|o| SettingsOption {
            label: o.label.as_str().into(),
            swatched: !o.ground.is_empty(),
            ground: color(&o.ground),
            accent: color(&o.accent),
        })
        .collect();
    ui.set_picker(settings.picker.as_str().into());
    ui.set_options(list(options));
    ui.set_chosen(settings.chosen);
    if new_list {
        ui.set_options_offset(0.0);
    }
}
