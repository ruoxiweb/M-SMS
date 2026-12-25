import AppKit
import SwiftUI

/// Native AppKit NSVisualEffectView wrapper for true macOS desktop wallpaper vibrancy.
struct VisualEffectBackdrop: NSViewRepresentable {
    var material: NSVisualEffectView.Material = .underWindowBackground
    var blendingMode: NSVisualEffectView.BlendingMode = .behindWindow

    func makeNSView(context: Context) -> NSVisualEffectView {
        let view = NSVisualEffectView()
        view.material = material
        view.blendingMode = blendingMode
        view.state = .active
        view.isEmphasized = true
        return view
    }

    func updateNSView(_ nsView: NSVisualEffectView, context: Context) {
        nsView.material = material
        nsView.blendingMode = blendingMode
    }
}

/// Reusable Apple glass-surface card modifier with subtle specular highlight rim and hover lift.
struct GlassCardModifier: ViewModifier {
    var cornerRadius: CGFloat = 16
    var highlighted: Bool = false
    @State private var hovered = false

    func body(content: Content) -> some View {
        content
            .background(
                ZStack {
                    RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
                        .fill(.regularMaterial)
                    if highlighted {
                        RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
                            .fill(Color.accentColor.opacity(0.05))
                    }
                }
            )
            .overlay(
                RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
                    .strokeBorder(
                        LinearGradient(
                            colors: [
                                Color.white.opacity(hovered ? 0.55 : 0.35),
                                Color.white.opacity(0.08),
                                Color.primary.opacity(0.08),
                            ],
                            startPoint: .topLeading,
                            endPoint: .bottomTrailing
                        ),
                        lineWidth: highlighted ? 1.2 : 0.9
                    )
            )
            .shadow(
                color: Color.black.opacity(hovered ? 0.10 : 0.05),
                radius: hovered ? 14 : 8,
                x: 0,
                y: hovered ? 6 : 3
            )
            .scaleEffect(hovered ? 1.004 : 1.0)
            .animation(.easeOut(duration: 0.16), value: hovered)
            .onHover { hovered = $0 }
    }
}

extension View {
    func glassCard(cornerRadius: CGFloat = 16, highlighted: Bool = false) -> some View {
        modifier(GlassCardModifier(cornerRadius: cornerRadius, highlighted: highlighted))
    }
}
