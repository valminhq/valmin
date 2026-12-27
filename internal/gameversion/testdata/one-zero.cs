// The version constants of a 1.0 dedicated server, as assembly_valheim.dll declares them.
public class GameVersion
{
    public GameVersion(int major, int minor, int patch) { }
}

internal class Version
{
    public const uint c_networkVersion = 42u;
    public const int c_WorldGenVersion = 2;
    public const int c_WorldVersion = 42;
    public const int c_ItemDataVersion = 110;

    public static GameVersion CurrentVersion { get; } = new GameVersion(1, 0, 32);
}

// A type whose name begins with the one that states the versions.
internal class VersionNotes
{
    public const int c_WorldVersion = 8;
}

// A type after Version, so its fields end where the next type's begin.
internal class Other
{
    public const int c_WorldVersion = 7;
}
