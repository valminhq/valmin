// The version constants of a pre-1.0 dedicated server, as assembly_valheim.dll declares them.
public class GameVersion
{
    public GameVersion(int major, int minor, int patch) { }
}

internal class Version
{
    public const uint m_networkVersion = 36u;
    public const int m_worldVersion = 37;
    public const int m_oldestForwardCompatibleWorldVersion = 9;
    public const int c_WorldVersionGlobalKeys = 32;
    public const int m_itemDataVersion = 106;

    public static GameVersion CurrentVersion { get; } = new GameVersion(0, 221, 12);
}
